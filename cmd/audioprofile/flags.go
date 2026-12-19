package main

import (
	"strings"
	"time"
)

// watchInterval is the interval between two looks of -watch at the file (a variable for the tests).
var watchInterval = 250 * time.Millisecond

// fxList receives the occurrences of -fx, in order. Parsing happens afterwards, so as to
// return a single readable error.
type fxList []string

func (f *fxList) String() string     { return strings.Join(*f, " ") }
func (f *fxList) Set(v string) error { *f = append(*f, v); return nil }
