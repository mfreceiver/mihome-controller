package runner

import (
	"encoding/base64"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestWrapScript(t *testing.T) {
	s := wrapScript("Write-Output '你好 \"x\"'\nparam($a)")
	if !strings.Contains(s, "& {\nWrite-Output '你好 \"x\"'\nparam($a)\n}") {
		t.Fatalf("用户脚本应原样放在脚本块里:\n%s", s)
	}
	// 编码设置必须在用户脚本之前（否则不能出现在脚本块里），退出码逻辑在之后
	head := strings.Index(s, "[Console]::OutputEncoding=[Text.Encoding]::UTF8")
	block := strings.Index(s, "& {")
	tail := strings.Index(s, "exit $code")
	if !(head < block && block < tail) {
		t.Fatalf("脚本顺序不对:\n%s", s)
	}
	if !strings.Contains(s, "if (-not $?) { $code = 1 }") || !strings.Contains(s, "$code = $LASTEXITCODE") {
		t.Fatalf("缺少退出码判断:\n%s", s)
	}
}

func TestEncodeCommand(t *testing.T) {
	script := "Write-Output '中文 ✓'"
	enc := encodeCommand(script)
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw)%2 != 0 {
		t.Fatalf("UTF-16LE 应为偶数长度: %d", len(raw))
	}
	units := make([]uint16, len(raw)/2)
	for i := range units {
		units[i] = uint16(raw[2*i]) | uint16(raw[2*i+1])<<8
	}
	if got := string(utf16.Decode(units)); got != script {
		t.Fatalf("解码结果不对: %q", got)
	}
	if !strings.HasSuffix(enc, "=") && len(raw)%3 != 0 {
		t.Fatalf("应为标准 Base64: %s", enc)
	}
}
