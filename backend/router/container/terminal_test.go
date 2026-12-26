package container

import "testing"

func TestParseTerminalResize(t *testing.T) {
	for _, tc := range []struct {
		name       string
		message    string
		wantHeight uint
		wantWidth  uint
		wantOK     bool
	}{
		{name: "valid dimensions", message: `{"type":"resize","cols":120,"rows":40}`, wantHeight: 40, wantWidth: 120, wantOK: true},
		{name: "max dimensions accepted", message: `{"type":"resize","cols":1000,"rows":1000}`, wantHeight: 1000, wantWidth: 1000, wantOK: true},
		{name: "negative cols ignored", message: `{"type":"resize","cols":-1,"rows":24}`, wantOK: true},
		{name: "negative rows ignored", message: `{"type":"resize","cols":80,"rows":-5}`, wantOK: true},
		{name: "zero cols ignored", message: `{"type":"resize","cols":0,"rows":24}`, wantOK: true},
		{name: "zero rows ignored", message: `{"type":"resize","cols":80,"rows":0}`, wantOK: true},
		{name: "oversized cols ignored", message: `{"type":"resize","cols":1001,"rows":24}`, wantOK: true},
		{name: "oversized rows ignored", message: `{"type":"resize","cols":80,"rows":1001}`, wantOK: true},
		{name: "non-resize JSON is input", message: `{"type":"input","data":"ls\n"}`, wantOK: false},
		{name: "JSON without type is input", message: `{"cols":80,"rows":24}`, wantOK: false},
		{name: "plain text is input", message: "ls\n", wantOK: false},
		{name: "invalid JSON is input", message: `{bad`, wantOK: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			height, width, ok := parseTerminalResize([]byte(tc.message))
			if height != tc.wantHeight || width != tc.wantWidth || ok != tc.wantOK {
				t.Fatalf("parseTerminalResize(%q) = (%d, %d, %v), want (%d, %d, %v)",
					tc.message, height, width, ok, tc.wantHeight, tc.wantWidth, tc.wantOK)
			}
		})
	}
}
