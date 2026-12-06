package syncer

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
)

const (
	DefaultCipher     = "aes-256-gcm"
	DefaultKDF        = "pbkdf2-sha256"
	DefaultIterations = 120000
	AuthIterations    = 100000
	maxDecompressSize = 8 * 1024 * 1024 // 8 MB safety cap
)

// DeriveAuthHash computes a domain-separated login verifier from (username, password).
// This hash is sent to the server for authentication and is cryptographically independent
// from the local AES-256-GCM encryption key.
func DeriveAuthHash(username, password string) string {
	salt := []byte("s8sync:auth:v1:" + username)
	derived := pbkdf2SHA256([]byte(password), salt, AuthIterations, 32)
	return hex.EncodeToString(derived)
}

// EncSecretForAccount builds the domain-separated input secret used with a per-snapshot random salt
// for local AES-256-GCM encryption. Never leaves S8.
func EncSecretForAccount(username, password string) string {
	return "s8sync:enc:v1:" + username + ":" + password
}

type EncryptedFields struct {
	Cipher     string `json:"cipher"`
	KDF        string `json:"kdf"`
	Iterations int    `json:"iterations"`
	Salt       string `json:"salt"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
}

// pbkdf2SHA256 implements RFC 2898 PBKDF2-HMAC-SHA256 using only Go stdlib.
func pbkdf2SHA256(password, salt []byte, iter, keyLen int) []byte {
	prf := func(key, data []byte) []byte {
		h := hmac.New(sha256.New, key)
		h.Write(data)
		return h.Sum(nil)
	}
	hashLen := sha256.Size
	numBlocks := (keyLen + hashLen - 1) / hashLen
	out := make([]byte, 0, numBlocks*hashLen)
	var blockIdx [4]byte
	for block := 1; block <= numBlocks; block++ {
		binary.BigEndian.PutUint32(blockIdx[:], uint32(block))
		saltBlock := make([]byte, len(salt)+4)
		copy(saltBlock, salt)
		copy(saltBlock[len(salt):], blockIdx[:])

		u := prf(password, saltBlock)
		t := make([]byte, len(u))
		copy(t, u)
		for i := 1; i < iter; i++ {
			u = prf(password, u)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLen]
}

// EncryptPayload gzips plaintext and encrypts it with AES-256-GCM using a PBKDF2-derived key.
func EncryptPayload(plaintext []byte, passphrase string) (EncryptedFields, error) {
	if passphrase == "" {
		return EncryptedFields{}, fmt.Errorf("加密口令不能为空")
	}
	var gzBuf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&gzBuf, gzip.BestCompression)
	if err != nil {
		return EncryptedFields{}, err
	}
	if _, err := gz.Write(plaintext); err != nil {
		return EncryptedFields{}, err
	}
	if err := gz.Close(); err != nil {
		return EncryptedFields{}, err
	}

	salt := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return EncryptedFields{}, err
	}
	key := pbkdf2SHA256([]byte(passphrase), salt, DefaultIterations, 32)

	block, err := aes.NewCipher(key)
	if err != nil {
		return EncryptedFields{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return EncryptedFields{}, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return EncryptedFields{}, err
	}
	ct := gcm.Seal(nil, nonce, gzBuf.Bytes(), nil)

	return EncryptedFields{
		Cipher:     DefaultCipher,
		KDF:        DefaultKDF,
		Iterations: DefaultIterations,
		Salt:       base64.StdEncoding.EncodeToString(salt),
		Nonce:      base64.StdEncoding.EncodeToString(nonce),
		Ciphertext: base64.StdEncoding.EncodeToString(ct),
	}, nil
}

// DecryptPayload decrypts AES-256-GCM and gunzips the plaintext payload.
func DecryptPayload(ef EncryptedFields, passphrase string) ([]byte, error) {
	if passphrase == "" {
		return nil, fmt.Errorf("请输入解密口令")
	}
	if ef.Cipher != "" && ef.Cipher != DefaultCipher {
		return nil, fmt.Errorf("不支持的加密算法: %s", ef.Cipher)
	}
	if ef.KDF != "" && ef.KDF != DefaultKDF {
		return nil, fmt.Errorf("不支持的密钥派生算法: %s", ef.KDF)
	}
	iter := ef.Iterations
	if iter < 10000 || iter > 2000000 {
		return nil, fmt.Errorf("无效的 PBKDF2 迭代次数: %d", iter)
	}
	salt, err := base64.StdEncoding.DecodeString(ef.Salt)
	if err != nil || len(salt) < 8 {
		return nil, fmt.Errorf("无效的加密 salt")
	}
	nonce, err := base64.StdEncoding.DecodeString(ef.Nonce)
	if err != nil {
		return nil, fmt.Errorf("无效的加密 nonce")
	}
	ct, err := base64.StdEncoding.DecodeString(ef.Ciphertext)
	if err != nil || len(ct) == 0 {
		return nil, fmt.Errorf("无效的密文数据")
	}

	key := pbkdf2SHA256([]byte(passphrase), salt, iter, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, fmt.Errorf("nonce 长度不匹配")
	}
	compressed, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		return nil, fmt.Errorf("解密失败：加密口令不正确或快照已损坏")
	}

	gr, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, fmt.Errorf("解压快照失败: %w", err)
	}
	defer gr.Close()
	plain, err := io.ReadAll(io.LimitReader(gr, maxDecompressSize+1))
	if err != nil {
		return nil, fmt.Errorf("读取解压快照失败: %w", err)
	}
	if len(plain) > maxDecompressSize {
		return nil, fmt.Errorf("快照解压后超出安全大小限制")
	}
	return plain, nil
}
