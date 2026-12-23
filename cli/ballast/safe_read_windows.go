//go:build windows

package main

import "os"

func openProjectFile(path string) (*os.File, error) {
	return os.Open(path)
}
