package sso

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"strings"
)

// storeTicketRecord keeps the encrypted UUID in the same one-time record as the grant. storeTicketRecord 将加密的 UUID 与授权信息保存在同一条一次性记录中。
type storeTicketRecord struct {
	// Credential stores a digest in place of the raw lightweight Ticket at rest. Credential 在持久化轻量票据时用摘要替换票据原文。
	Credential Ticket
	// SealedToken is consumed together with the Ticket. SealedToken 随票据一同消费。
	SealedToken []byte
}

// storeTicketCipher uses the Ticket's 32 random bytes, which are never persisted in the protocol store. storeTicketCipher 使用不落入协议存储的票据随机字节作为一次性密钥。
func storeTicketCipher(value string) (cipher.AEAD, error) {
	raw, ok := strings.CutPrefix(value, storeTicketPrefix)
	if !ok || len(raw) != 2*TicketLength {
		return nil, ErrInvalidTicket
	}
	key, err := hex.DecodeString(raw)
	if err != nil {
		return nil, ErrInvalidTicket
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// openSharedToken recovers the UUID only after local redemption and checks its center binding. openSharedToken 仅在本地兑换成功后取出 UUID 并校验中心关联。
func (record *storeTicketRecord) openSharedToken() (string, error) {
	t := &record.Credential
	if !t.Used || t.Grant == nil || t.Grant.Independent {
		return "", ErrInvalidTicket
	}
	aead, err := storeTicketCipher(t.Ticket)
	if err != nil {
		return "", err
	}
	raw, err := aead.Open(nil, nil, record.SealedToken, []byte(t.ClientID))
	if err != nil || !validSharedToken(string(raw)) || sessionDigest(string(raw)) != t.Grant.CenterSessionID {
		return "", ErrInvalidTicket
	}
	return string(raw), nil
}
