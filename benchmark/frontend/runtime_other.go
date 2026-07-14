//go:build !linux

package frontend

import "errors"

func openRuntimeAt(string) (*Client, []string, error) {
	return nil, nil, errors.New("benchmark frontend requires Linux")
}
