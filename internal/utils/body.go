package utils

import (
	"bytes"
	"io"
)

// replayBody keeps the original closer across repeated reads. replayBody 在重复读取时保留最初的关闭方法。
type replayBody struct {
	*bytes.Buffer
	io.Closer
}

// ReadAndRestoreBody keeps the request body readable downstream and preserves its original Close method. ReadAndRestoreBody 让下游仍可读取请求体，并保留原始关闭方法。
func ReadAndRestoreBody(body *io.ReadCloser) ([]byte, error) {
	if body == nil || *body == nil {
		return nil, nil
	}
	replay, ok := (*body).(*replayBody)
	if !ok {
		data, err := io.ReadAll(*body)
		if err != nil {
			return nil, err
		}
		replay = &replayBody{bytes.NewBuffer(data), *body}
		*body = replay
	}

	// Keep edits to the returned bytes local to the caller. 避免调用方修改返回值时影响下游读取。
	return bytes.Clone(replay.Bytes()), nil
}
