"""Build the Owlee route inventory from the axum router source.

Usage: python3 -I conformance/tools/routes.py [apps/server/src] [--sig]
The source directory defaults to apps/server/src in this repository.
"""
import re, sys, os

REPO = os.path.normpath(os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", ".."))
ARGS = [a for a in sys.argv[1:] if a != "--sig"]
SRC = ARGS[0] if ARGS else os.path.join(REPO, "apps/server/src")
SIG = "--sig" in sys.argv

# (file, router fn) -> (path prefix, owner, default auth, auth override for product routers)
GROUPS = [
    ("routes.rs", "router", "/api", None, None),
    ("accounts.rs", "routes", "/api", "accounts", None),
    ("workspaces.rs", "routes", "/api", "accounts", None),
    ("invitations.rs", "routes", "/api", "accounts", None),
    ("insights/routes.rs", "api_routes", "/api", "insights", None),
    ("telemetry/mod.rs", "api_routes", "/api", "telemetry", None),
    ("errors/mod.rs", "privacy_routes", "/api", "errortrack", "session"),
    ("api_tokens.rs", "routes", "/api", "accounts", "session"),
    ("errors/mod.rs", "api_routes", "/api", "errortrack", "session or API token (errors:*)"),
    ("errors/mod.rs", "replay_recording_routes", "/api", "errortrack", "session or API token (replays:read)"),
    ("openapi.rs", "routes", "/api", "ops", "public"),
    ("insights/routes.rs", "ingest_routes", "/api", "insights", None),
    ("errors/mod.rs", "ingest_routes", "/api", "errortrack", "DSN key"),
    ("telemetry/mod.rs", "otlp_routes", "", "telemetry", "ingest key"),
    ("insights/routes.rs", "public_routes", "", "insights", "public"),
]

def read(rel):
    with open(os.path.join(SRC, rel)) as f:
        return f.read()

def body_of(text, fn):
    m = re.search(r"(pub(\(crate\))? )?fn %s\(" % re.escape(fn), text)
    i = text.index("{", m.end())
    depth, j = 0, i
    while True:
        c = text[j]
        if c == "{": depth += 1
        elif c == "}":
            depth -= 1
            if depth == 0: return m.start(), text[i:j]
        j += 1

def balanced(s, start):
    depth = 0
    for j in range(start, len(s)):
        if s[j] == "(": depth += 1
        elif s[j] == ")":
            depth -= 1
            if depth == 0: return s[start + 1:j], j
    raise ValueError

def line_of(text, off):
    return text.count("\n", 0, off) + 1

MOD_FILE = {
    "crate::mcp": "mcp.rs", "crate::dashboard": "dashboard.rs", "http": "errors/http.rs",
    "replay_http": "errors/replay_http.rs", "ingest": "errors/ingest.rs",
    "sources": "telemetry/sources.rs", "logs": "telemetry/logs.rs",
    "traces": "telemetry/traces.rs", "otlp": "telemetry/otlp.rs",
}

def find_handler(group_file, handler):
    if "::" in handler:
        mod, name = handler.rsplit("::", 1)
        rel = MOD_FILE[mod]
    else:
        rel, name = group_file, handler
    text = read(rel)
    m = re.search(r"\n(pub(\([a-z]+\))? )?async fn %s\b" % re.escape(name), text)
    if not m:
        return rel, 0, ""
    end = text.index("{", m.end())
    return rel, line_of(text, m.start() + 1), " ".join(text[m.start():end].split())

PUBLIC_SETS_SESSION = {"register_complete", "recovery_complete", "login", "setup_complete", "register"}
AUTH_OVERRIDE = {"handle": "API token (bearer only)", "agent_checks": "agent token",
                 "agent_heartbeat": "agent token", "agent_result": "agent token",
                 "receive": "public (site id in body)", "preflight": "public"}
OWNER_BY_PREFIX = [("/api/health", "ops"), ("/api/meta", "ops"), ("/api/auth", "accounts"),
                   ("/api/setup", "accounts"), ("/api/admin", "accounts"), ("/api/overview", "status"),
                   ("/api/dashboard", "ops"), ("/api/mcp", "ops"), ("/api/", "status")]

def owner_for(path):
    return next(o for pre, o in OWNER_BY_PREFIX if path.startswith(pre))

def auth_for(handler, sig, default):
    name = handler.split("::")[-1]
    if name in AUTH_OVERRIDE: return AUTH_OVERRIDE[name]
    if default: return default
    if name in PUBLIC_SETS_SESSION and "CookieJar" in sig: return "public (sets session)"
    return classify(sig)

def classify(sig):
    if "Member" in sig: return "session"
    if "AgentAuth" in sig or "agent_token" in sig: return "agent token"
    if "CookieJar" in sig: return "session"
    return "public"

rows = []
for rel, fn, prefix, owner, auth in GROUPS:
    text = read(rel)
    fstart, body = body_of(text, fn)
    base = text.index(body, fstart)
    for m in re.finditer(r"\.route\(\s*\"([^\"]+)\",", body):
        args, _ = balanced(body, m.start() + len(".route") )
        path = prefix + m.group(1)
        expr = args[args.index(",") + 1:]
        for mm in re.finditer(r"(?:axum::routing::)?\b(get|post|put|delete|patch|head|options)\(\s*([\w:]+)\s*\)", expr):
            method = mm.group(1).upper()
            hrel, hline, sig = find_handler(rel, mm.group(2))
            rows.append(dict(method=method, path=path, handler=mm.group(2), ref="%s:%d" % (hrel, hline),
                             route_ref="%s:%d" % (rel, line_of(text, base + m.start())),
                             owner=owner or owner_for(path), auth=auth_for(mm.group(2), sig, auth), sig=sig))

print("| Method | Path | Auth | Rust handler | Go package |\n|---|---|---|---|---|")
for r in rows:
    print("| `%s` | `%s` | %s | `%s` %s | %s |" % (r["method"], r["path"], r["auth"], r["handler"].split("::")[-1], r["ref"], r["owner"]))
    if SIG: print("    ", r["sig"][:300])
print(len(rows), "rows", file=sys.stderr)
