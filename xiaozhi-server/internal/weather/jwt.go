package weather

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"strings"
)

// parseEd25519PrivateKey 解析和风 JWT 用的 Ed25519 私钥。
// 兼容三种填法：完整 PEM（-----BEGIN PRIVATE KEY-----）、去掉首尾行的 base64、
// 以及 OpenSSL genpkey 生成的 PKCS8 DER base64。
func parseEd25519PrivateKey(raw string) (ed25519.PrivateKey, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, fmt.Errorf("Ed25519 私钥为空")
	}
	var der []byte
	if strings.Contains(s, "-----BEGIN") {
		block, _ := pem.Decode([]byte(s))
		if block == nil {
			return nil, fmt.Errorf("私钥 PEM 解析失败，请粘贴完整内容（含 BEGIN/END 行）")
		}
		der = block.Bytes
	} else {
		b, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			b, err = base64.RawStdEncoding.DecodeString(s)
		}
		if err != nil {
			return nil, fmt.Errorf("私钥既不是 PEM 也不是 base64: %w", err)
		}
		der = b
	}
	key, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, fmt.Errorf("解析 PKCS8 私钥失败（请用 openssl genpkey -algorithm ED25519 生成）: %w", err)
	}
	priv, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("私钥不是 Ed25519 类型: %T", key)
	}
	if len(priv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("Ed25519 私钥长度异常: %d", len(priv))
	}
	return priv, nil
}
