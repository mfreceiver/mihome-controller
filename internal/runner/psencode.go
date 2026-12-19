package runner

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"unicode/utf16"
)

// encodeCommand 把脚本编码成 powershell -EncodedCommand 需要的形式（UTF-16LE + Base64）。
// 用编码传递而不是 -Command "<脚本>"，脚本里的引号、中文、多行都不会被命令行解析破坏。
func encodeCommand(script string) string {
	units := utf16.Encode([]rune(script))
	buf := make([]byte, 2*len(units))
	for i, u := range units {
		binary.LittleEndian.PutUint16(buf[2*i:], u)
	}
	return base64.StdEncoding.EncodeToString(buf)
}

// wrapScript 把用户脚本包成完整的 PowerShell 脚本：
//
//   - 先让 PowerShell 用 UTF-8 输出，日志里的中文不乱码；
//   - 用户脚本放在 & { ... } 里，param(...) 仍然可用，编码设置也不会被插到脚本前面；
//   - 末尾根据 $? 与 $LASTEXITCODE 决定退出码，让失败能被日志看到。
//
// 不支持 using 语句（using 必须出现在脚本最顶层，不能放在脚本块里）。
func wrapScript(script string) string {
	var b bytes.Buffer
	b.WriteString("[Console]::OutputEncoding=[Text.Encoding]::UTF8; $ProgressPreference='SilentlyContinue'\n& {\n")
	b.WriteString(script)
	b.WriteString("\n}\n$code = 0\nif (-not $?) { $code = 1 }\n" +
		"if ($null -ne $LASTEXITCODE -and $LASTEXITCODE -ne 0) { $code = $LASTEXITCODE }\nexit $code\n")
	return b.String()
}
