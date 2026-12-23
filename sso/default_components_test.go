package sso

import (
	"testing"

	jsoncodec "github.com/Zany2/dtoken-go/codec/json"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// TestDefaultComponents verifies the shared codec and a private store for each server. TestDefaultComponents 验证公共编解码器和每个服务端独立的存储实例。
func TestDefaultComponents(t *testing.T) {
	server := NewServer()
	defer server.Close()
	other := NewServer()
	defer other.Close()
	if _, ok := server.storage.(*memory.Storage); !ok || server.storage == other.storage {
		t.Fatal("expected separate instances of the common memory storage")
	}
	codec, ok := server.serializer.(jsoncodec.JSONSerializer)
	if !ok {
		t.Fatalf("unexpected default codec %T", server.serializer)
	}
	if codec.Name() != "json" {
		t.Fatalf("Name() = %q, want json", codec.Name())
	}

	raw, err := codec.Encode(map[string]any{"loginId": "user-1", "active": true})
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	var decoded struct {
		LoginID string `json:"loginId"`
		Active  bool   `json:"active"`
	}
	if err = codec.Decode(raw, &decoded); err != nil {
		t.Fatalf("Decode() error = %v", err)
	}
	if decoded.LoginID != "user-1" || !decoded.Active {
		t.Fatalf("decoded = %+v, want user-1 active", decoded)
	}
}

// TestNilCodecSelection keeps typed nil pointers out of the stored codec interface. TestNilCodecSelection 验证构造时不会将带类型的空指针作为编解码器保存。
func TestNilCodecSelection(t *testing.T) {
	var missing *jsoncodec.JSONSerializer
	for name, server := range map[string]*Server{
		"option": NewServer(WithCodec(missing)),
		"direct": NewServerWithConfig(DefaultAuthType, DefaultKeyPrefix, nil, missing, nil),
	} {
		t.Run(name, func(t *testing.T) {
			defer server.Close()
			if _, ok := server.serializer.(JSONCodec); !ok {
				t.Fatalf("expected default JSON codec, got %T", server.serializer)
			}
			if err := server.RegisterClient(&Client{ClientID: "demo"}); err != nil {
				t.Fatal(err)
			}
			if got, err := server.GetClient("demo"); err != nil || got == nil || got.ClientID != "demo" {
				t.Fatalf("client round trip failed: %v", err)
			}
		})
	}

	explicit := &bindingTestCodec{}
	server := NewServer(WithCodec(explicit), WithCodec(missing))
	defer server.Close()
	if server.serializer != explicit {
		t.Fatal("nil option replaced an explicitly configured codec")
	}
}

// TestCodecDecodeInvalidJSON verifies invalid JSON returns an error. TestCodecDecodeInvalidJSON 验证非法 JSON 会返回错误。
func TestCodecDecodeInvalidJSON(t *testing.T) {
	var decoded map[string]any
	if err := (JSONCodec{}).Decode([]byte("{"), &decoded); err == nil {
		t.Fatal("Decode(invalid) error = nil, want error")
	}
}
