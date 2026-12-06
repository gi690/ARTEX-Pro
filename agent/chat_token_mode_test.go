package agent

import "testing"

func TestChatModeMaxTokens(t *testing.T) {
	tests := []struct {
		name       string
		mode       string
		configured int
		want       int
	}{
		{name: "low default", mode: "low", want: 1024},
		{name: "low respects smaller configured cap", mode: "low", configured: 512, want: 512},
		{name: "low reduces larger configured cap", mode: "low", configured: 8192, want: 1024},
		{name: "high default", mode: "high", want: 4096},
		{name: "high respects smaller configured cap", mode: "high", configured: 2048, want: 2048},
		{name: "high caps larger configured value", mode: "high", configured: 8192, want: 4096},
		{name: "ultra default", mode: "ultra", want: 8000},
		{name: "ultra respects smaller configured cap", mode: "ultra", configured: 4096, want: 4096},
		{name: "ultra caps larger configured value", mode: "ultra", configured: 12000, want: 8000},
		{name: "unset preserves provider default", configured: 0, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := chatModeMaxTokens(tt.mode, tt.configured); got != tt.want {
				t.Fatalf("chatModeMaxTokens(%q, %d) = %d, want %d", tt.mode, tt.configured, got, tt.want)
			}
		})
	}
}
