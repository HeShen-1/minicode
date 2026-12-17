//go:build !unix

package mcp

import "testing"

func ignoreSIGTERMForTest() {}

func waitPIDGone(t *testing.T, _ int) {
	t.Helper()
}
