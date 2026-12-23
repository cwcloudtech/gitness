package api

import (
	"encoding/json"
	"io"
	"net/http"

	"gitness-api/internal/httpx"
)

// decodeBody reads the JSON of a request whatever its Content-Type (git-lfs has its own).
func decodeBody(c *C, v any) error {
	if err := json.NewDecoder(io.LimitReader(http.MaxBytesReader(c.W, c.R.Body, 32<<20), 32<<20)).Decode(v); err != nil {
		return httpx.BadRequest("the JSON is invalid")
	}
	return nil
}
