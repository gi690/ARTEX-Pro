package server

import "testing"

func TestValidateKnowledgeText(t *testing.T) {
	tests := []struct {
		name string
		text string
		wantErr bool
	}{
		{name: "ordinary note", text: "Use PostgreSQL transactions and add integration tests", wantErr: false},
		{name: "api key", text: "api_key=abc123", wantErr: true},
		{name: "password", text: "password: example-value", wantErr: true},
		{name: "private key", text: "-----BEGIN PRIVATE KEY-----", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateKnowledgeText(tt.text)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateKnowledgeText() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
