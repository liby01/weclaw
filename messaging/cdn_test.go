package messaging

import (
	"bytes"
	"crypto/aes"
	"testing"
)

func TestEncryptDecryptAESECB_Roundtrip(t *testing.T) {
	key := []byte("0123456789abcdef") // 16-byte AES-128 key

	tests := []struct {
		name      string
		plaintext []byte
	}{
		{"short text", []byte("hello")},
		{"exact block size", bytes.Repeat([]byte("A"), aes.BlockSize)},
		{"multi block", bytes.Repeat([]byte("B"), aes.BlockSize*3+7)},
		{"empty", []byte{}},
		{"single byte", []byte{0x42}},
		{"binary data", []byte{0x00, 0xFF, 0x80, 0x01}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			encrypted, err := encryptAESECB(tt.plaintext, key)
			if err != nil {
				t.Fatalf("encrypt failed: %v", err)
			}

			decrypted, err := decryptAESECB(encrypted, key)
			if err != nil {
				t.Fatalf("decrypt failed: %v", err)
			}

			if !bytes.Equal(decrypted, tt.plaintext) {
				t.Errorf("roundtrip mismatch: got %v, want %v", decrypted, tt.plaintext)
			}
		})
	}
}

func TestDecryptAESECB_InvalidPadding(t *testing.T) {
	key := []byte("0123456789abcdef")

	tests := []struct {
		name       string
		ciphertext []byte
	}{
		{
			"inconsistent padding bytes",
			func() []byte {
				// Create a block where last byte says pad=4 but other pad bytes differ
				block := make([]byte, aes.BlockSize)
				for i := range block {
					block[i] = 0x41 // 'A'
				}
				block[15] = 4 // says 4 bytes of padding
				block[14] = 4 // correct
				block[13] = 4 // correct
				block[12] = 9 // WRONG — should be 4
				// Encrypt this block to get valid ciphertext with bad padding
				encrypted, _ := encryptRawBlock(block, key)
				return encrypted
			}(),
		},
		{
			"pad byte zero",
			func() []byte {
				block := make([]byte, aes.BlockSize)
				block[15] = 0 // invalid: pad=0
				encrypted, _ := encryptRawBlock(block, key)
				return encrypted
			}(),
		},
		{
			"pad byte too large",
			func() []byte {
				block := make([]byte, aes.BlockSize)
				block[15] = aes.BlockSize + 1 // invalid: exceeds block size
				encrypted, _ := encryptRawBlock(block, key)
				return encrypted
			}(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := decryptAESECB(tt.ciphertext, key)
			if err == nil {
				t.Error("expected error for invalid padding, got nil")
			}
		})
	}
}

// encryptRawBlock encrypts a single 16-byte block without adding PKCS7 padding.
func encryptRawBlock(block, key []byte) ([]byte, error) {
	cipher, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, aes.BlockSize)
	cipher.Encrypt(out, block)
	return out, nil
}

func TestAESECBPaddedSize(t *testing.T) {
	tests := []struct {
		input    int
		expected int
	}{
		{0, 16},
		{1, 16},
		{15, 16},
		{16, 32}, // exact block boundary: always adds full padding block
		{17, 32},
		{32, 48},
	}
	for _, tt := range tests {
		got := aesECBPaddedSize(tt.input)
		if got != tt.expected {
			t.Errorf("aesECBPaddedSize(%d) = %d, want %d", tt.input, got, tt.expected)
		}
	}
}
