package messaging

import "testing"

func TestTruncate_ASCII(t *testing.T) {
	tests := []struct {
		input    string
		n        int
		expected string
	}{
		{"hello", 10, "hello"},
		{"hello", 5, "hello"},
		{"hello world", 5, "hello..."},
		{"", 5, ""},
		{"a", 1, "a"},
		{"ab", 1, "a..."},
	}
	for _, tt := range tests {
		got := truncate(tt.input, tt.n)
		if got != tt.expected {
			t.Errorf("truncate(%q, %d) = %q, want %q", tt.input, tt.n, got, tt.expected)
		}
	}
}

func TestTruncate_Unicode(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		n        int
		expected string
	}{
		{"chinese within limit", "你好世界", 10, "你好世界"},
		{"chinese exact limit", "你好世界", 4, "你好世界"},
		{"chinese truncate", "你好世界再见", 4, "你好世界..."},
		{"mixed ascii+chinese", "hi你好世界", 4, "hi你好..."},
		{"emoji", "😀😃😄😁😆", 3, "😀😃😄..."},
		{"single chinese char", "你", 1, "你"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := truncate(tt.input, tt.n)
			if got != tt.expected {
				t.Errorf("truncate(%q, %d) = %q, want %q", tt.input, tt.n, got, tt.expected)
			}
		})
	}
}
