#!/usr/bin/env bash
# 重新生成 Windows 可执行文件的资源（图标 + 清单）。
#
# 用法：tools/make-resources.sh
# 依赖：Go（临时下载 akavel/rsrc）、Python3 + Pillow（生成图标，可选）。
set -euo pipefail
cd "$(dirname "$0")/.."

if python3 -c "import PIL" 2>/dev/null; then
  python3 tools/make-icon.py
else
  echo "未安装 Pillow，跳过图标绘制，沿用现有 app.ico" >&2
fi

(cd cmd/mihome-controller && go run github.com/akavel/rsrc@latest \
  -manifest app.manifest -ico app.ico -arch amd64 -o rsrc_windows_amd64.syso)
echo "已生成 cmd/mihome-controller/rsrc_windows_amd64.syso"
