package crypto

import (
	"strings"
	"testing"
)

func TestEncryptDecrypt(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	enc, err := NewEncrypter(key)
	if err != nil {
		t.Fatal(err)
	}
	ct, err := enc.Encrypt("token-rahasia")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ct, "token-rahasia") {
		t.Fatal("ciphertext memuat plaintext")
	}
	pt, err := enc.Decrypt(ct)
	if err != nil || pt != "token-rahasia" {
		t.Fatalf("decrypt = %q, err=%v", pt, err)
	}
	otherKey := make([]byte, 32)
	other, _ := NewEncrypter(otherKey)
	if _, err := other.Decrypt(ct); err == nil {
		t.Fatal("dekripsi dengan kunci lain seharusnya gagal")
	}
}

func TestHashAndVerifyPassword(t *testing.T) {
	hash, err := HashPassword("password-panjang-123")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$") {
		t.Fatalf("format hash salah: %s", hash)
	}
	if !VerifyPassword("password-panjang-123", hash) {
		t.Fatal("password benar harus terverifikasi")
	}
	if VerifyPassword("password-salah", hash) {
		t.Fatal("password salah tidak boleh terverifikasi")
	}
}
