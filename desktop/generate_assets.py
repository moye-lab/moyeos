#!/usr/bin/env python3
"""MoyeOS 1.0.2 桌面资产生成：深蓝壁纸（1920x1080 / 1366x768）+ 统一图标。

全部程序生成（Pillow），不使用概念图本身——概念图是设计基准，不是
壁纸素材，更不把文字排版烤进壁纸（docs/1.0.2/03 §1/§2）。颜色读
同目录 palette.json（单一来源）。图标：深蓝圆角底 + 亮色几何符号，
512px 入 hicolor；Manager 另出 -gray 灰显版（未安装状态）。

用法：generate_assets.py [输出目录，默认同目录 assets/]
产物随仓库提交；镜像构建不依赖 Pillow，只有改资产时才重跑本脚本。
"""
import json
import math
import os
import sys

from PIL import Image, ImageDraw, ImageFilter, ImageFont

HERE = os.path.dirname(os.path.abspath(__file__))
P = json.load(open(os.path.join(HERE, "palette.json"), encoding="utf-8"))


def rgb(h):
    return tuple(int(h[i:i + 2], 16) for i in (1, 3, 5))


def mix(a, b, t):
    return tuple(round(x + (y - x) * t) for x, y in zip(a, b))


def font(size, bold=True):
    for p in ("/usr/share/fonts/truetype/dejavu/DejaVuSans%s.ttf" % ("-Bold" if bold else ""),
              "/usr/share/fonts/truetype/liberation/LiberationSans%s.ttf" % ("-Bold" if bold else "")):
        if os.path.exists(p):
            return ImageFont.truetype(p, size)
    return ImageFont.load_default()


def wallpaper(w, h):
    """深蓝渐变 + 克制光波 + 右下品牌标识。无文字排版、无假数据。"""
    img = Image.new("RGB", (w, h))
    deep, bg, hi = rgb("#03102c"), rgb("#062258"), rgb("#0b3f92")
    px = img.load()
    for y in range(h):
        for x in range(0, w, 4):  # 4px 步进再模糊，渐变无色带且快
            t = (x / w * 0.55 + (1 - y / h) * 0.45)
            c = mix(deep, bg, min(1.0, t * 1.15)) if t < 0.75 else mix(bg, hi, (t - 0.75) * 2.2)
            for dx in range(4):
                if x + dx < w:
                    px[x + dx, y] = c
    img = img.filter(ImageFilter.GaussianBlur(3))
    # 大面积辉光（右上主光 + 左下辅光），概念图的亮蓝底气
    for gx, gy, gr, col, al in ((0.86, 0.06, 0.62, "#0d55c4", 190),
                                (0.10, 0.96, 0.55, "#0a3f9c", 165),
                                (0.55, 0.55, 0.42, "#083a86", 120)):
        layer = Image.new("RGBA", (w, h), (0, 0, 0, 0))
        r = gr * w
        ImageDraw.Draw(layer).ellipse(
            [gx * w - r, gy * h - r * h / w, gx * w + r, gy * h + r * h / w],
            fill=rgb(col) + (al,))
        img = Image.alpha_composite(
            img.convert("RGBA"),
            layer.filter(ImageFilter.GaussianBlur(max(30, w // 16)))).convert("RGB")
    # 光波：几条正弦光带，先画在叠层上模糊发光，再叠一条细亮线
    for k, (y0, amp, per, ph, col, alpha, wd) in enumerate([
            (0.72, 0.10, 1.15, 0.4, P["accent_strong"], 120, 26),
            (0.78, 0.13, 0.90, 1.7, P["accent"], 90, 14),
            (0.66, 0.08, 1.40, 3.1, "#12479e", 110, 40),
            (0.84, 0.06, 1.05, 5.0, P["accent2"], 46, 8)]):
        layer = Image.new("RGBA", (w, h), (0, 0, 0, 0))
        d = ImageDraw.Draw(layer)
        pts = [(x, h * y0 + math.sin(x / w * math.pi * 2 * per + ph) * h * amp
                - x / w * h * 0.10) for x in range(-20, w + 21, 6)]
        d.line(pts, fill=rgb(col) + (alpha,), width=max(2, round(wd * w / 1920)),
               joint="curve")
        img = Image.alpha_composite(
            img.convert("RGBA"),
            layer.filter(ImageFilter.GaussianBlur(max(6, w // 90)))).convert("RGB")
        d = ImageDraw.Draw(img, "RGBA")
        fill_layer = Image.new("RGBA", (w, h), (0, 0, 0, 0))
        ImageDraw.Draw(fill_layer).polygon(
            pts + [(w + 20, h), (-20, h)], fill=rgb(col) + (34,))
        img = Image.alpha_composite(img.convert("RGBA"), fill_layer).convert("RGB")
        d = ImageDraw.Draw(img, "RGBA")
        d.line(pts, fill=rgb(col) + (min(230, alpha + 110),),
               width=max(1, round(2.2 * w / 1920)), joint="curve")
    # 远景光点（克制，不抢窗口）
    d = ImageDraw.Draw(img, "RGBA")
    seed = 20261212
    for _ in range(90):
        seed = (seed * 1103515245 + 12345) % (1 << 31)
        x = seed % w
        seed = (seed * 1103515245 + 12345) % (1 << 31)
        y = int((seed % 1000) / 1000 * h * 0.62)
        r = 1 + seed % 2
        d.ellipse([x - r, y - r, x + r, y + r], fill=rgb(P["accent"]) + (60 + seed % 90,))
    # 右下品牌：双峰 M 标识 + MoyeOS，半透明小字（壁纸标识，不是界面）
    s = w / 1920
    cx, cy = w - 250 * s, h - 96 * s
    draw_m(d, cx - 150 * s, cy, 62 * s, rgb(P["accent"]) + (205,), max(2, round(7 * s)))
    d.text((cx - 66 * s, cy - 26 * s), "MoyeOS", font=font(max(14, round(40 * s))),
           fill=rgb(P["text"]) + (215,))
    return img


def draw_m(d, cx, cy, r, col, wd):
    """双峰 M（两条圆弧峰），MoyeOS 标识。"""
    pts = []
    for i in range(101):
        t = i / 100
        x = cx - r + 2 * r * t
        y = cy + r * 0.62 - abs(math.sin(t * math.pi * 2)) * r * 1.05
        pts.append((x, y))
    d.line(pts, fill=col, width=wd, joint="curve")


def icon_base(accent):
    S = 512
    img = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    d = ImageDraw.Draw(img)
    top, bot = rgb("#0e2d63"), rgb("#051633")
    for y in range(24, S - 24):
        d.line([(24, y), (S - 24, y)], fill=mix(top, bot, (y - 24) / (S - 48)) + (255,))
    mask = Image.new("L", (S, S), 0)
    ImageDraw.Draw(mask).rounded_rectangle([24, 24, S - 24, S - 24], 96, fill=255)
    img.putalpha(mask)
    d = ImageDraw.Draw(img)
    d.rounded_rectangle([24, 24, S - 24, S - 24], 96, outline=rgb(accent) + (255,), width=7)
    return img, d


def make_icons():
    A, T, C = rgb(P["accent"]) + (255,), rgb(P["text"]) + (255,), rgb(P["accent2"]) + (255,)
    icons = {}

    img, d = icon_base(P["accent"])  # Center：双峰 M + 节点
    draw_m(d, 256, 262, 140, A, 30)
    for x, y in ((116, 349), (256, 349), (396, 349)):
        d.ellipse([x - 17, y - 17, x + 17, y + 17], fill=C)
    icons["moyeos-center"] = img

    img, d = icon_base(P["accent"])  # 应用中心：四宫格
    for i, col in enumerate((A, C, rgb(P["warn"]) + (255,), A)):
        x, y = 128 + (i % 2) * 140, 128 + (i // 2) * 140
        d.rounded_rectangle([x, y, x + 116, y + 116], 30, fill=col)
    icons["moyeos-app-center"] = img

    img, d = icon_base(P["accent"])  # Mihomo：M 字
    d.text((256, 250), "M", font=font(300), fill=T, anchor="mm")
    d.line([(140, 400), (372, 400)], fill=C, width=16)
    icons["moyeos-mihomo-manager"] = img

    img, d = icon_base(P["accent"])  # Docker：集装箱叠放 + 波浪
    for i in range(3):
        x = 108 + i * 104
        d.rounded_rectangle([x, 238, x + 92, 322], 12, outline=A, width=13)
    for i in range(2):
        x = 160 + i * 104
        d.rounded_rectangle([x, 140, x + 92, 224], 12, outline=T, width=13)
    pts = [(x, 392 + math.sin(x / 46) * 16) for x in range(96, 417, 6)]
    d.line(pts, fill=C, width=15, joint="curve")
    icons["moyeos-docker-manager"] = img

    img, d = icon_base(P["ok"])  # AdGuard：盾 + 勾
    d.polygon([(256, 96), (392, 150), (392, 272), (256, 424), (120, 272), (120, 150)],
              outline=rgb(P["ok"]) + (255,), width=20)
    d.line([(182, 262), (240, 322), (340, 196)], fill=T, width=30, joint="curve")
    icons["moyeos-adguard-manager"] = img

    img, d = icon_base("#ff7a88")  # WireGuard：隧道六边形 + 通路
    pts = [(256 + 150 * math.cos(math.radians(60 * i - 90)),
            256 + 150 * math.sin(math.radians(60 * i - 90))) for i in range(6)]
    d.polygon(pts, outline=rgb("#ff7a88") + (255,), width=20)
    d.line([(176, 336), (256, 200), (336, 336)], fill=T, width=26, joint="curve")
    d.ellipse([238, 182, 274, 218], fill=C)
    icons["moyeos-wireguard-manager"] = img

    img, d = icon_base(P["accent"])  # 系统设置：齿轮
    for i in range(8):
        a = math.radians(i * 45)
        x, y = 256 + 138 * math.cos(a), 256 + 138 * math.sin(a)
        d.line([(256 + 96 * math.cos(a), 256 + 96 * math.sin(a)), (x, y)], fill=A, width=42)
    d.ellipse([150, 150, 362, 362], fill=A)
    d.ellipse([206, 206, 306, 306], fill=rgb("#071c42") + (255,))
    icons["moyeos-settings"] = img

    img, d = icon_base(P["accent"])  # 文件：文件夹
    d.rounded_rectangle([104, 168, 248, 220], 18, fill=rgb(P["warn"]) + (255,))
    d.rounded_rectangle([96, 196, 416, 388], 26, fill=rgb("#f2b544") + (255,))
    d.rounded_rectangle([96, 196, 416, 244], 26, fill=rgb(P["warn"]) + (255,))
    icons["moyeos-files"] = img

    img, d = icon_base(P["accent"])  # 浏览器：地球
    d.ellipse([106, 106, 406, 406], outline=A, width=18)
    d.ellipse([186, 106, 326, 406], outline=A, width=12)
    d.line([(106, 256), (406, 256)], fill=A, width=12)
    d.arc([106, 150, 406, 330], 20, 160, fill=C, width=12)
    d.arc([106, 182, 406, 362], 200, 340, fill=C, width=12)
    icons["moyeos-browser"] = img

    img, d = icon_base(P["accent"])  # 终端
    d.rounded_rectangle([92, 120, 420, 392], 28, fill=rgb("#020a1f") + (255,),
                        outline=A, width=10)
    d.text((140, 196), ">_", font=font(150), fill=C)
    icons["moyeos-terminal"] = img

    img, d = icon_base(P["accent"])  # 启动器菜单
    draw_m(d, 256, 256, 120, T, 34)
    icons["moyeos-menu"] = img
    return icons


def gray(img):
    """未安装灰显版：去色 + 压暗，形状可辨、状态明确。"""
    a = img.split()[3]
    g = img.convert("L").point(lambda v: int(v * 0.62 + 28))
    out = Image.merge("RGBA", (g, g, g, a))
    return out


def main():
    out = sys.argv[1] if len(sys.argv) > 1 else os.path.join(HERE, "assets")
    os.makedirs(os.path.join(out, "icons"), exist_ok=True)
    for w, h in ((1920, 1080), (1366, 768)):
        p = os.path.join(out, f"moyeos-wallpaper-{w}x{h}.png")
        wallpaper(w, h).save(p, optimize=True)
        print(p)
    for name, img in make_icons().items():
        img.save(os.path.join(out, "icons", name + ".png"), optimize=True)
        if name.endswith("-manager"):
            gray(img).save(os.path.join(out, "icons", name + "-gray.png"), optimize=True)
        print(name)


if __name__ == "__main__":
    main()
