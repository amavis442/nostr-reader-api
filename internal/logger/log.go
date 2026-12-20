// Package logger provides helpers for log messages.
package logger

import (
	"fmt"
	"path"
	"runtime"
)

// GetCallerInfo returns "Func=<function>, file=<file>:<line>" for the stack
// frame skip levels up: 0 is GetCallerInfo itself, 1 the function that calls
// it. It returns "runtime.Caller() failed" when that frame cannot be found.
func GetCallerInfo(skip int) (info string) {

	pc, file, lineNo, ok := runtime.Caller(skip)
	if !ok {

		info = "runtime.Caller() failed"
		return
	}
	funcName := runtime.FuncForPC(pc).Name()
	fileName := path.Base(file) // The Base function returns the last element of the path
	return fmt.Sprintf("Func=%s, file=%s:%d", funcName, fileName, lineNo)
}
