//go:build !unix

package executor

func helperProcessGroup() int { return 0 }
