package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

var invalidRecord = errors.New("原记录不可用，请核对本人、路径及私有权限")

// Publish a complete new record once. Never overwrite an earlier request.
func save(path string, r record) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".desk-*")
	if err != nil {
		return invalidRecord
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(r)
	if err == nil {
		err = f.Sync()
	}
	if f.Close() != nil || err != nil || os.Link(f.Name(), path) != nil {
		return invalidRecord
	}
	d, err := os.Open(dir)
	if err != nil {
		return invalidRecord
	}
	defer d.Close()
	if d.Sync() != nil {
		return invalidRecord
	}
	return nil
}

func restore(path string, r *record) error {
	f, err := os.Open(path)
	if err != nil {
		return invalidRecord
	}
	defer f.Close()
	info, err := f.Stat()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	var saved record
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || dec.Decode(&saved) != nil || dec.Decode(new(any)) != io.EOF || saved.account != r.account || saved.Input.ClientRequestID == "" {
		return invalidRecord
	}
	*r = saved
	return nil
}
