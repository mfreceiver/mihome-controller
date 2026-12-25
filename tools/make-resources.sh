#!/usr/bin/env bash
# 重新生成 Windows 可执行文件的资源（图标 + 清单）。
#
# 用法：tools/make-resources.sh
# 依赖：Go（用 `go run` 临时下载固定版本的 akavel/rsrc，可用环境变量 RSRC_VERSION 覆写）、
#       Python3 + Pillow（生成图标，可选；未安装时沿用现有 app.ico）。
set -euo pipefail
cd "$(dirname "$0")/.."

if python3 -c "import PIL" 2>/dev/null; then
  python3 tools/make-icon.py
else
  echo "未安装 Pillow，跳过图标绘制，沿用现有 app.ico" >&2
fi

# 固定版本而不是 @latest：生成的 rsrc_windows_amd64.syso 可复现，不会随上游发版悄悄变化。
RSRC_VERSION="${RSRC_VERSION:-v0.10.2}"
(cd cmd/mihome-controller && go run "github.com/akavel/rsrc@${RSRC_VERSION}" \
  -manifest app.manifest -ico app.ico -arch amd64 -o rsrc_windows_amd64.syso)
echo "已生成 cmd/mihome-controller/rsrc_windows_amd64.syso"
