package platform

// Problem is an RFC 9457 problem body. Clients branch on Code, not on prose.
// The field order is the order of the JSON keys.
type Problem struct {
	Type   string            `json:"type"`
	Title  string            `json:"title"`
	Status int               `json:"status"`
	Code   string            `json:"code"`
	Detail string            `json:"detail"`
	Fields map[string]string `json:"fields,omitzero"`
}

func ProblemUnauthorized() Problem {
	return Problem{
		Type:   "https://owlee.io/problems/unauthorized",
		Title:  "Unauthorized",
		Status: 401,
		Code:   "unauthorized",
		Detail: "Sign in to continue.",
	}
}

func ProblemNotFound() Problem {
	return Problem{
		Type:   "https://owlee.io/problems/not-found",
		Title:  "Not found",
		Status: 404,
		Code:   "not_found",
		Detail: "That resource does not exist.",
	}
}

func ProblemConflict(detail string) Problem {
	return Problem{
		Type:   "https://owlee.io/problems/conflict",
		Title:  "Conflict",
		Status: 409,
		Code:   "conflict",
		Detail: detail,
	}
}

// ProblemValidation always prints "fields", also when the map is empty.
func ProblemValidation(fields map[string]string) Problem {
	if fields == nil {
		fields = map[string]string{}
	}
	return Problem{
		Type:   "https://owlee.io/problems/validation-failed",
		Title:  "Validation failed",
		Status: 422,
		Code:   "validation_failed",
		Detail: "One or more fields are invalid.",
		Fields: fields,
	}
}

func ProblemInternal() Problem {
	return Problem{
		Type:   "https://owlee.io/problems/internal-error",
		Title:  "Internal server error",
		Status: 500,
		Code:   "internal_error",
		Detail: "An unexpected error occurred.",
	}
}
