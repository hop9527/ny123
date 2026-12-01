//go:build !linux || !amd64

package agent

import "time"

func wallSeconds() int64 { return time.Now().Unix() }
