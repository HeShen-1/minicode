//go:build !unix

package runner

import "testing"

func ignoreRunnerSIGTERMForTest() {}

func waitRunnerPIDGone(t *testing.T, _ int) {
	t.Helper()
}

func sendSIGTERMForTest(int) error { return nil }

const isUnixTest = false
