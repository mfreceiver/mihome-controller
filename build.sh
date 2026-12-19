#!/usr/bin/env bash
# 构建 mihome-controller（Windows 托盘程序），产物放在 dist/windows/amd64/。
#
# 用法：./build.sh
#
# 需要 Go 1.23+。在 Linux / macOS 上交叉编译不需要额外工具链。
# 图标与清单已编译进 cmd/mihome-controller/rsrc_windows_amd64.syso；修改 app.ico / app.manifest 后
# 运行 tools/make-resources.sh 重新生成。
set -euo pipefail

cd "$(dirname "$0")"

VERSION="1.0.0"
OUT="dist/windows/amd64"

if [ "$#" -gt 0 ]; then
  echo "用法：./build.sh（不接受参数，只构建 Windows 版本）" >&2
  exit 1
fi

mkdir -p "$OUT"
# windowsgui 子系统：双击 / 随系统启动时没有控制台窗口；直接双击会显示主窗口，最小化或
# 关闭后隐藏到托盘，加 -hidden 参数（随系统启动的默认方式）则启动时只出现托盘图标
echo "构建 windows/amd64: $OUT/mihome-controller.exe"
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath \
  -ldflags "-s -w -X main.version=${VERSION} -H windowsgui" -o "$OUT/mihome-controller.exe" ./cmd/mihome-controller
cp MacActionConfig.json README.md "$OUT/"

echo
echo "完成。产物："
find dist -type f | sort
