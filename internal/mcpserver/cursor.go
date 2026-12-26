package mcpserver

import (
	"encoding/base64"
	"encoding/json"
	"errors"
)

var (
	errFromMissing   = errors.New("from is missing: name the start of the period")
	errInvalidCursor = errors.New("the cursor is invalid: use next_cursor of the previous answer unchanged, or start again without a cursor")
)

func encodeCursor[Request changeRequest | logRequest](request Request) string {
	encoded, _ := json.Marshal(request) // numbers and texts can always be encoded

	return base64.RawURLEncoding.EncodeToString(encoded)
}

func decodeCursor[Request changeRequest | logRequest](cursor string) (Request, error) {
	var request Request
	decoded, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return request, errInvalidCursor
	}
	if err := json.Unmarshal(decoded, &request); err != nil {
		return request, errInvalidCursor
	}

	return request, nil
}
