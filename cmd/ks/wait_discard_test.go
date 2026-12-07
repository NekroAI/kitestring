package main

import (
	"os"
	"testing"
)

func TestStdoutDiscarded(t *testing.T) {
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if !stdoutDiscarded(null) {
		t.Error("/dev/null 应判为被丢弃")
	}
	f, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if stdoutDiscarded(f) {
		t.Error("普通文件（Claude Code 后台运行的输出文件）不应判为被丢弃")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if stdoutDiscarded(w) {
		t.Error("管道不应判为被丢弃")
	}
}
