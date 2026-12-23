package main

import (
	"fmt"
	"io"
	"os"
)

// readProjectFile accepts only a bounded, regular repository file. The first
// check gives a useful error; openProjectFile applies the platform's safe open
// flags so a swapped symlink or FIFO cannot turn discovery into a blocking read.
func readProjectFile(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular project file: %s", path)
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("project file exceeds %d bytes: %s", limit, path)
	}
	file, err := openProjectFile(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular project file: %s", path)
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("project file exceeds %d bytes: %s", limit, path)
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("project file exceeds %d bytes: %s", limit, path)
	}
	return data, nil
}
