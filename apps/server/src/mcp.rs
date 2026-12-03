//! Remote MCP server over Streamable HTTP. Every reply is one JSON body, with
//! no sessions and no SSE. A tool call is a request to `product_routes` with
//! the caller's token, so MCP can never do more than the REST API allows. Each
//! operation of the OpenAPI document is a tool.

use std::sync::LazyLock;

use axum::body::{Body, Bytes};
use axum::extract::State;
use axum::http::header::{AUTHORIZATION, CONTENT_ENCODING, CONTENT_TYPE, ORIGIN};
use axum::http::{HeaderMap, Method, Request, StatusCode};
use axum::response::{IntoResponse, Response};
use axum::{Json, Router};
use http_body_util::BodyExt;
use owlee_errors::decode_body;
use owlee_platform::TimestampMillis;
use percent_encoding::{NON_ALPHANUMERIC, utf8_percent_encode};
use serde_json::{Map, Value, json};
use tower::ServiceExt;

use crate::api_tokens::{self, Scope};
use crate::error::AppError;
use crate::openapi::V1;
use crate::state::AppState;

/// Newest first. An unknown requested version gets the newest.
const PROTOCOL_VERSIONS: [&str; 3] = ["2025-11-25", "2025-06-18", "2025-03-26"];
const INSTRUCTIONS: &str = "Owlee: error tracking, uptime monitors and status pages, product analytics, \
     logs and traces, and workspace settings. tools/list holds only the tools the token's scopes \
     allow, so a client with a tool limit takes a token with fewer scopes. \
     Common setups: create_project first, since most things belong to a project. \
     Error tracking: create_error_app, whose answer holds the DSN for the SDK. \
     Analytics: create_site adds its domain to the workspace unverified; list_domains shows the \
     TXT record (verify_name, verify_value) to publish, then verify_domain checks it. get_site \
     shows the tracker values and whether a verified domain covers the site. \
     Uptime: test_monitor tries a check without saving it, then create_monitor, \
     create_notification_channel with the monitor ids, \
     test_notification_channel, then create_status_page with the monitor ids. \
     Logs and traces: create_telemetry_source answers with the ingest token once. \
     Issue ids also accept short ids such as APP-12. The same token works with the REST API, \
     described by the OpenAPI document at /api/v1/openapi.json, where each tool is the operation \
     with the same operationId.";

const PARSE_ERROR: i64 = -32700;
const INVALID_REQUEST: i64 = -32600;
const METHOD_NOT_FOUND: i64 = -32601;
const INVALID_PARAMS: i64 = -32602;
const INTERNAL_ERROR: i64 = -32603;

static TOOLS: LazyLock<Vec<Tool>> = LazyLock::new(|| tools(&V1));
static ROUTES: LazyLock<Router<AppState>> = LazyLock::new(api_tokens::product_routes);

#[derive(Clone, Copy)]
enum In {
    Path,
    Query,
    Body,
}

struct Tool {
    name: String,
    method: Method,
    /// `{name}` segments take the path arguments.
    path: String,
    scope: Scope,
    /// Every argument the tool takes, and where the request carries it.
    arguments: Vec<(String, In)>,
    required: Vec<String>,
    body_required: bool,
    /// The tool's entry in `tools/list`.
    listing: Value,
}

/// Every operation of the document, sorted by name. A document that does not
/// make valid tools is a build bug, so it panics.
fn tools(document: &Value) -> Vec<Tool> {
    let paths = document["paths"]
        .as_object()
        .expect("the document has paths");
    let mut tools: Vec<Tool> = paths
        .iter()
        .flat_map(|(path, item)| {
            let operations = item.as_object().expect("a path item is an object");
            operations
                .iter()
                .filter(|(key, _)| {
                    matches!(key.as_str(), "get" | "put" | "post" | "patch" | "delete")
                })
                .map(move |(method, operation)| tool(document, path, item, method, operation))
        })
        .collect();
    tools.sort_by(|a, b| a.name.cmp(&b.name));
    tools
}

/// The input schema has one property per path and query parameter, plus one
/// per property of the JSON body. The body must be an object whose property
/// names differ from the parameters'. Every `$ref` is inlined, so the schema
/// stands alone for MCP clients.
fn tool(document: &Value, path: &str, item: &Value, method: &str, operation: &Value) -> Tool {
    let name = operation["operationId"]
        .as_str()
        .unwrap_or_else(|| panic!("{method} {path} has no operationId"))
        .to_owned();
    let scope = operation["x-required-scope"]
        .as_str()
        .and_then(Scope::parse)
        .unwrap_or_else(|| panic!("{name} has no valid x-required-scope"));
    let method = Method::from_bytes(method.to_uppercase().as_bytes())
        .unwrap_or_else(|_| panic!("{name} has an invalid method"));

    let mut arguments = Vec::new();
    let mut properties = Map::new();
    let mut required = Vec::new();
    // Path item parameters first, so an operation parameter of the same name replaces them.
    let parameters = [&item["parameters"], &operation["parameters"]];
    for parameter in parameters.into_iter().filter_map(Value::as_array).flatten() {
        let parameter = inline(document, parameter, &mut Vec::new());
        let key = parameter["name"]
            .as_str()
            .unwrap_or_else(|| panic!("{name} has a parameter without a name"))
            .to_owned();
        let at = match parameter["in"].as_str() {
            Some("path") => In::Path,
            Some("query") => In::Query,
            other => panic!("{name}: parameter {key} is in {other:?}, not path or query"),
        };
        let mut schema = parameter
            .get("schema")
            .cloned()
            .unwrap_or_else(|| json!({}));
        if let Some(description) = parameter.get("description") {
            schema["description"] = description.clone();
        }
        arguments.retain(|(existing, _)| *existing != key);
        required.retain(|existing| *existing != key);
        if parameter["required"] == json!(true) {
            required.push(key.clone());
        }
        properties.insert(key.clone(), schema);
        arguments.push((key, at));
    }

    let mut body_required = false;
    if let Some(body) = operation.get("requestBody") {
        let body = inline(document, body, &mut Vec::new());
        let schema = &body["content"]["application/json"]["schema"];
        let fields = schema["properties"]
            .as_object()
            .unwrap_or_else(|| panic!("{name}: the JSON body is not an object with properties"));
        for (key, field) in fields {
            assert!(
                !properties.contains_key(key),
                "{name}: body property {key} has the name of a parameter"
            );
            properties.insert(key.clone(), field.clone());
            arguments.push((key.clone(), In::Body));
        }
        body_required = body["required"] == json!(true);
        if body_required {
            let fields = schema["required"].as_array().into_iter().flatten();
            required.extend(fields.filter_map(Value::as_str).map(str::to_owned));
        }
    }

    let summary = operation["summary"].as_str().unwrap_or_default();
    let description = match operation["description"].as_str() {
        Some(description) => format!("{summary}. {description}"),
        None => summary.to_owned(),
    };
    let listing = json!({
        "name": name,
        "title": summary,
        "description": description,
        "inputSchema": {
            "type": "object",
            "properties": properties,
            "required": required,
            "additionalProperties": false,
        },
        "annotations": annotations(&method, summary),
    });
    Tool {
        name,
        method,
        path: path.to_owned(),
        scope,
        arguments,
        required,
        body_required,
        listing,
    }
}

/// MCP tool annotations follow the HTTP method: GET reads, PUT and DELETE
/// give the same state when repeated, and only DELETE destroys. The tools act
/// on the workspace, not on an open world.
fn annotations(method: &Method, title: &str) -> Value {
    let read_only = *method == Method::GET;
    let destructive = *method == Method::DELETE;
    let idempotent = read_only || *method == Method::PUT || destructive;
    json!({
        "title": title,
        "readOnlyHint": read_only,
        "destructiveHint": destructive,
        "idempotentHint": idempotent,
        "openWorldHint": false,
    })
}

/// `value` with every `$ref` replaced by its target. Keys next to a `$ref`,
/// such as a `description`, override the target's.
fn inline(document: &Value, value: &Value, seen: &mut Vec<String>) -> Value {
    match value {
        Value::Object(map) => {
            let Some(Value::String(pointer)) = map.get("$ref") else {
                return Value::Object(
                    map.iter()
                        .map(|(key, value)| (key.clone(), inline(document, value, seen)))
                        .collect(),
                );
            };
            assert!(!seen.contains(pointer), "{pointer} refers to itself");
            let target = pointer
                .strip_prefix('#')
                .and_then(|pointer| document.pointer(pointer))
                .unwrap_or_else(|| panic!("{pointer} is not in the document"));
            seen.push(pointer.clone());
            let mut inlined = inline(document, target, seen);
            seen.pop();
            if let Value::Object(inlined) = &mut inlined {
                for (key, value) in map.iter().filter(|(key, _)| *key != "$ref") {
                    inlined.insert(key.clone(), inline(document, value, seen));
                }
            }
            inlined
        }
        Value::Array(items) => Value::Array(
            items
                .iter()
                .map(|item| inline(document, item, seen))
                .collect(),
        ),
        other => other.clone(),
    }
}

struct RpcError {
    code: i64,
    message: String,
}

impl RpcError {
    fn new(code: i64, message: impl Into<String>) -> Self {
        Self {
            code,
            message: message.into(),
        }
    }
}

pub async fn handle(State(state): State<AppState>, headers: HeaderMap, body: Bytes) -> Response {
    let expected = state.config.public_origin.trim_end_matches('/');
    if let Some(origin) = headers.get(ORIGIN)
        && origin.as_bytes() != expected.as_bytes()
    {
        return AppError::CrossOrigin {
            expected: expected.to_owned(),
            received: Some(String::from_utf8_lossy(origin.as_bytes()).into_owned()),
        }
        .into_response();
    }
    let Some(token) = api_tokens::bearer(&headers) else {
        return AppError::Unauthorized.into_response();
    };
    let owner = match api_tokens::authenticate(&state, token, TimestampMillis::now()).await {
        Ok(owner) => owner,
        Err(error) => return error.into_response(),
    };
    let message = match serde_json::from_slice::<Value>(&body) {
        Ok(Value::Object(message)) => message,
        Ok(_) => {
            return failure(
                StatusCode::BAD_REQUEST,
                Value::Null,
                RpcError::new(INVALID_REQUEST, "Send one JSON-RPC message, not a batch."),
            );
        }
        Err(_) => {
            return failure(
                StatusCode::BAD_REQUEST,
                Value::Null,
                RpcError::new(PARSE_ERROR, "The body is not JSON."),
            );
        }
    };
    // Notifications and client responses carry no id and get no reply.
    let (Some(method), Some(id)) = (
        message.get("method").and_then(Value::as_str),
        message.get("id").cloned(),
    ) else {
        return StatusCode::ACCEPTED.into_response();
    };
    let params = message.get("params").cloned().unwrap_or(Value::Null);
    let result = match method {
        "initialize" => Ok(initialize(&params)),
        "ping" => Ok(json!({})),
        "server/discover" => Ok(discover()),
        "tools/list" => Ok(json!({
            "tools": TOOLS
                .iter()
                .filter(|tool| owner.scopes.contains(&tool.scope))
                .map(|tool| &tool.listing)
                .collect::<Vec<_>>(),
        })),
        "tools/call" => call_tool(&state, &headers, &params).await,
        _ => Err(RpcError::new(
            METHOD_NOT_FOUND,
            format!("Unknown method {method}."),
        )),
    };
    match result {
        Ok(result) => Json(json!({ "jsonrpc": "2.0", "id": id, "result": result })).into_response(),
        Err(error) => failure(StatusCode::OK, id, error),
    }
}

fn failure(status: StatusCode, id: Value, error: RpcError) -> Response {
    (
        status,
        Json(json!({
            "jsonrpc": "2.0",
            "id": id,
            "error": { "code": error.code, "message": error.message },
        })),
    )
        .into_response()
}

fn server_info() -> Value {
    json!({ "name": "owlee", "version": env!("CARGO_PKG_VERSION") })
}

fn initialize(params: &Value) -> Value {
    let requested = params.get("protocolVersion").and_then(Value::as_str);
    let version = PROTOCOL_VERSIONS
        .into_iter()
        .find(|version| Some(*version) == requested)
        .unwrap_or(PROTOCOL_VERSIONS[0]);
    json!({
        "protocolVersion": version,
        "capabilities": { "tools": { "listChanged": false } },
        "serverInfo": server_info(),
        "instructions": INSTRUCTIONS,
    })
}

fn discover() -> Value {
    json!({
        "resultType": "complete",
        "supportedVersions": PROTOCOL_VERSIONS,
        "capabilities": { "tools": {} },
        "instructions": INSTRUCTIONS,
        "_meta": { "io.modelcontextprotocol/serverInfo": server_info() },
    })
}

async fn call_tool(
    state: &AppState,
    headers: &HeaderMap,
    params: &Value,
) -> Result<Value, RpcError> {
    let name = params
        .get("name")
        .and_then(Value::as_str)
        .ok_or_else(|| RpcError::new(INVALID_PARAMS, "Name the tool to call."))?;
    let tool = TOOLS
        .iter()
        .find(|tool| tool.name == name)
        .ok_or_else(|| RpcError::new(INVALID_PARAMS, format!("Unknown tool {name}.")))?;
    let empty = Map::new();
    let arguments = match params.get("arguments") {
        None | Some(Value::Null) => &empty,
        Some(Value::Object(arguments)) => arguments,
        Some(_) => {
            return Err(RpcError::new(
                INVALID_PARAMS,
                "arguments must be an object.",
            ));
        }
    };
    let request = build_request(tool, arguments, headers)?;
    let response = ROUTES
        .clone()
        .with_state(state.clone())
        .oneshot(request)
        .await
        .map_err(|_| RpcError::new(INTERNAL_ERROR, "The tool failed."))?;
    let status = response.status();
    let headers = response.headers().clone();
    let bytes = response
        .into_body()
        .collect()
        .await
        .map_err(|_| RpcError::new(INTERNAL_ERROR, "The tool failed."))?
        .to_bytes();
    Ok(tool_result(status, &headers, &bytes))
}

/// The most a compressed answer, such as a replay segment, inflates to.
const MAX_INFLATED: usize = 16 * 1024 * 1024;

/// A JSON answer is pretty text, and an object also `structuredContent`. An
/// error keeps the problem JSON as its text. An empty answer, such as a 204,
/// says "Done.", and bytes that are not UTF-8 are described, not sent.
fn tool_result(status: StatusCode, headers: &HeaderMap, bytes: &[u8]) -> Value {
    let is_error = !status.is_success();
    let encoding = headers
        .get(CONTENT_ENCODING)
        .and_then(|value| value.to_str().ok());
    let decoded = match encoding {
        Some(encoding) => decode_body(Some(encoding), bytes, MAX_INFLATED).ok(),
        None => Some(bytes.to_vec()),
    };
    let json = decoded
        .as_deref()
        .and_then(|bytes| serde_json::from_slice::<Value>(bytes).ok());
    let text = match (&json, decoded.as_deref().map(std::str::from_utf8)) {
        (Some(json), _) => serde_json::to_string_pretty(json).unwrap_or_default(),
        (None, Some(Ok(""))) if is_error => status.to_string(),
        (None, Some(Ok(""))) => "Done.".to_owned(),
        (None, Some(Ok(text))) => text.to_owned(),
        (None, _) => {
            let content_type = headers
                .get(CONTENT_TYPE)
                .and_then(|value| value.to_str().ok())
                .unwrap_or("application/octet-stream");
            format!(
                "The answer is {} bytes of {content_type}, which a tool result does not show. \
                 Fetch it from the REST API.",
                bytes.len()
            )
        }
    };
    let mut result = json!({
        "content": [{ "type": "text", "text": text }],
        "isError": is_error,
    });
    if !is_error && let Some(json) = json.filter(Value::is_object) {
        result["structuredContent"] = json;
    }
    result
}

/// Path and query arguments become percent-encoded text, and a null one is
/// left out. Body arguments keep their JSON types, null included, since a
/// body null can mean "use the default".
fn build_request(
    tool: &Tool,
    arguments: &Map<String, Value>,
    headers: &HeaderMap,
) -> Result<Request<Body>, RpcError> {
    if let Some(unknown) = arguments
        .keys()
        .find(|key| tool.arguments.iter().all(|(name, _)| name != *key))
    {
        return Err(RpcError::new(
            INVALID_PARAMS,
            format!("{} has no argument {unknown}.", tool.name),
        ));
    }
    // A required body property may be null, such as a quota that inherits
    // the instance cap.
    if let Some((missing, _)) = tool.arguments.iter().find(|(name, at)| {
        tool.required.contains(name)
            && arguments
                .get(name)
                .is_none_or(|value| value.is_null() && !matches!(at, In::Body))
    }) {
        return Err(RpcError::new(
            INVALID_PARAMS,
            format!("{} needs {missing}.", tool.name),
        ));
    }
    let mut path = tool.path.clone();
    let mut query = Vec::new();
    let mut body = Map::new();
    for (name, at) in &tool.arguments {
        let Some(value) = arguments.get(name) else {
            continue;
        };
        match at {
            In::Path | In::Query if value.is_null() => {}
            In::Path => path = path.replace(&format!("{{{name}}}"), &encode(name, value)?),
            In::Query => query.push(format!("{name}={}", encode(name, value)?)),
            In::Body => {
                body.insert(name.clone(), value.clone());
            }
        }
    }
    if !query.is_empty() {
        path = format!("{path}?{}", query.join("&"));
    }
    let mut request = Request::builder().method(tool.method.clone()).uri(path);
    if let Some(authorization) = headers.get(AUTHORIZATION) {
        request = request.header(AUTHORIZATION, authorization);
    }
    let body = if body.is_empty() && !tool.body_required {
        Body::empty()
    } else {
        request = request.header(CONTENT_TYPE, "application/json");
        Body::from(Value::Object(body).to_string())
    };
    request
        .body(body)
        .map_err(|_| RpcError::new(INVALID_PARAMS, "The arguments do not form a valid request."))
}

fn encode(name: &str, value: &Value) -> Result<String, RpcError> {
    let text = match value {
        Value::String(text) => text.clone(),
        Value::Number(number) => number.to_string(),
        Value::Bool(flag) => flag.to_string(),
        _ => {
            return Err(RpcError::new(
                INVALID_PARAMS,
                format!("{name} must be a string, number, or boolean."),
            ));
        }
    };
    Ok(utf8_percent_encode(&text, NON_ALPHANUMERIC).to_string())
}
