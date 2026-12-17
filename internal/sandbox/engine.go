package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
)

func (m *manager) engine(ctx context.Context, method, path string, in any, read func(*json.Decoder) error) int {
	var body bytes.Buffer
	if in != nil {
		if json.NewEncoder(&body).Encode(in) != nil {
			return 500
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://docker/v1.45/"+path, &body)
	if err != nil {
		return 500
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := m.client.Do(req)
	if err != nil {
		return 502
	}
	defer res.Body.Close()
	if res.StatusCode == 404 || res.StatusCode == 409 {
		return res.StatusCode
	}
	if res.StatusCode >= 400 {
		return 502
	}
	if read != nil && read(json.NewDecoder(res.Body)) != nil {
		return 502
	}
	return 200
}

func decode(target any) func(*json.Decoder) error {
	return func(d *json.Decoder) error { return d.Decode(target) }
}
