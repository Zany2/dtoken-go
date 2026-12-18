package utils

import (
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

type trackedBody struct {
	io.Reader
	closed bool
}

func (b *trackedBody) Close() error {
	b.closed = true
	return nil
}

// TestReadAndRestoreBody verifies repeated reads, independent snapshots and original Close propagation. TestReadAndRestoreBody 验证重复读取、快照隔离及原始关闭方法的调用。
func TestReadAndRestoreBody(t *testing.T) {
	original := &trackedBody{Reader: strings.NewReader("hello")}
	var body io.ReadCloser = original
	for i := 0; i < 2; i++ {
		data, err := ReadAndRestoreBody(&body)
		if err != nil || string(data) != "hello" || original.closed {
			t.Fatalf("read %d = %q, %v, closed=%v", i, data, err, original.closed)
		}
		data[0] = 'X'
	}
	if data, err := io.ReadAll(body); err != nil || string(data) != "hello" {
		t.Fatalf("downstream read = %q, %v", data, err)
	}
	if err := body.Close(); err != nil || !original.closed {
		t.Fatalf("Close() = %v, closed=%v", err, original.closed)
	}
}

// TestReadAndRestoreBodyUnavailable covers missing bodies and read failures. TestReadAndRestoreBody 覆盖空请求体和读取错误。
func TestReadAndRestoreBodyUnavailable(t *testing.T) {
	var body io.ReadCloser
	if data, err := ReadAndRestoreBody(&body); err != nil || data != nil || body != nil {
		t.Fatalf("nil body = %q, %v", data, err)
	}
	original := &trackedBody{Reader: iotest.ErrReader(io.ErrUnexpectedEOF)}
	body = original
	if data, err := ReadAndRestoreBody(&body); err != io.ErrUnexpectedEOF || data != nil || body != original {
		t.Fatalf("failed read = %q, %v", data, err)
	}
}
