#!/usr/bin/env python3
"""生成程序图标：internal/app/icon.png（托盘与窗口图标）与 cmd/mihome-controller/app.ico（exe 资源）。

需要 Pillow。直接运行：python3 tools/make-icon.py
"""
from pathlib import Path

from PIL import Image, ImageDraw

ROOT = Path(__file__).resolve().parent.parent
SIZE = 1024  # 超采样绘制后再缩小，得到抗锯齿边缘
OUT_PNG = ROOT / "internal" / "app" / "icon.png"
OUT_ICO = ROOT / "cmd" / "mihome-controller" / "app.ico"

TOP = (61, 128, 255)     # 顶部颜色
BOTTOM = (24, 58, 150)   # 底部颜色


def rounded_gradient(size: int, radius: int) -> Image.Image:
    img = Image.new("RGBA", (size, size), (0, 0, 0, 0))
    px = img.load()
    for y in range(size):
        t = y / (size - 1)
        color = tuple(int(a + (b - a) * t) for a, b in zip(TOP, BOTTOM)) + (255,)
        for x in range(size):
            px[x, y] = color
    mask = Image.new("L", (size, size), 0)
    ImageDraw.Draw(mask).rounded_rectangle((0, 0, size - 1, size - 1), radius=radius, fill=255)
    img.putalpha(mask)
    return img


def draw_glyph(img: Image.Image) -> None:
    size = img.size[0]
    d = ImageDraw.Draw(img)
    white = (255, 255, 255, 255)
    cx, cy = size / 2, size / 2 + size * 0.04
    r = size * 0.27          # 圆环半径
    w = size * 0.085         # 线宽
    # 电源符号：缺口在顶部的圆环 + 竖线
    d.arc((cx - r, cy - r, cx + r, cy + r), start=-60, end=240, fill=white, width=int(w))
    bar_h = size * 0.30
    bar_w = w * 1.15
    d.rounded_rectangle(
        (cx - bar_w / 2, cy - r - size * 0.06, cx + bar_w / 2, cy - r - size * 0.06 + bar_h),
        radius=int(bar_w / 2),
        fill=white,
    )


def main() -> None:
    big = rounded_gradient(SIZE, radius=int(SIZE * 0.22))
    draw_glyph(big)
    png = big.resize((256, 256), Image.LANCZOS)
    OUT_PNG.parent.mkdir(parents=True, exist_ok=True)
    png.save(OUT_PNG, optimize=True)
    sizes = [16, 24, 32, 48, 64, 128, 256]
    OUT_ICO.parent.mkdir(parents=True, exist_ok=True)
    big.save(OUT_ICO, format="ICO", sizes=[(s, s) for s in sizes])
    print(f"wrote {OUT_PNG.relative_to(ROOT)} and {OUT_ICO.relative_to(ROOT)}")


if __name__ == "__main__":
    main()
