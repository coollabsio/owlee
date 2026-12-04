package status

import (
	"encoding/json"
	"errors"
)

func unmarshalStrict(text string, target any) error { return json.Unmarshal([]byte(text), target) }

func asFinal(err error, target **errFinal) bool { return errors.As(err, target) }
