#!/usr/bin/env python3
"""MoyeOS 1.0.2 桌面资产生成：深蓝壁纸（1920x1080 / 1366x768）+ 统一图标。

全部程序生成（Pillow），不使用概念图本身——概念图是设计基准，不是
壁纸素材，更不把文字排版烤进壁纸（docs/1.0.2/03 §1/§2）。颜色读
同目录 palette.json（单一来源）。图标：深蓝圆角底 + 亮色几何符号，
512px 入 hicolor。Manager 未安装时桌面不显示（无灰显版）。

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


SS = 4  # 图标超采样倍数：2048 绘制后缩到 512，边缘/斜线不锯齿


def _s(v):
    return v * SS


def icon_base(accent):
    """统一图标底：同圆角、同内边距、同描边语言。accent 只做微 tint
    与描边色，八个图标摆一列时是一个家族，不是八张贴纸。"""
    S = 512 * SS
    img = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    d = ImageDraw.Draw(img)
    top = mix(rgb("#102f66"), rgb(accent), 0.16)
    bot = mix(rgb("#04122e"), rgb(accent), 0.05)
    inset, rad = _s(40), _s(116)
    for y in range(inset, S - inset):
        d.line([(inset, y), (S - inset, y)],
               fill=mix(top, bot, (y - inset) / (S - 2 * inset)) + (255,))
    mask = Image.new("L", (S, S), 0)
    ImageDraw.Draw(mask).rounded_rectangle(
        [inset, inset, S - inset, S - inset], rad, fill=255)
    img.putalpha(mask)
    d = ImageDraw.Draw(img)
    # 顶部高光 + accent 描边（细，不抢符号）
    d.rounded_rectangle([inset + _s(3), inset + _s(3), S - inset - _s(3),
                         S - inset - _s(3)], rad - _s(3),
                        outline=(255, 255, 255, 42), width=_s(3))
    d.rounded_rectangle([inset, inset, S - inset, S - inset], rad,
                        outline=rgb(accent) + (235,), width=_s(5))
    return img, d


def _line(d, pts, col, wd=26):
    d.line([(_s(x), _s(y)) for x, y in pts], fill=col, width=_s(wd),
           joint="curve")
    for x, y in (pts[0], pts[-1]):  # 圆头端点
        r = _s(wd) // 2
        d.ellipse([_s(x) - r, _s(y) - r, _s(x) + r, _s(y) + r], fill=col)


def _rr(d, box, rad, **kw):
    d.rounded_rectangle([_s(v) for v in box], _s(rad),
                        **{k: (_s(v) if k == "width" else v)
                           for k, v in kw.items()})


def _ellipse(d, box, **kw):
    d.ellipse([_s(v) for v in box],
              **{k: (_s(v) if k == "width" else v) for k, v in kw.items()})


def _finish(img):
    return img.resize((512, 512), Image.LANCZOS)


def make_icons():
    A, T, C = rgb(P["accent"]) + (255,), rgb(P["text"]) + (255,), rgb(P["accent2"]) + (255,)
    OK, WARN, ERR = rgb(P["ok"]) + (255,), rgb(P["warn"]) + (255,), rgb(P["err"]) + (255,)
    icons = {}

    img, d = icon_base(P["accent"])  # Center：双峰 M 波 + 三节点
    pts = [(256 - 132 + 264 * t / 100,
            268 + 74 - abs(math.sin(t / 100 * math.pi * 2)) * 128)
           for t in range(101)]
    _line(d, pts, A, 30)
    for x in (124, 256, 388):
        _ellipse(d, [x - 15, 372, x + 15, 402], fill=C)
    icons["moyeos-center"] = _finish(img)

    img, d = icon_base(P["accent2"])  # 应用商店：四宫格
    for i, col in enumerate((A, C, WARN, rgb("#7cc7ff") + (255,))):
        x, y = 132 + (i % 2) * 132, 132 + (i // 2) * 132
        _rr(d, [x, y, x + 116, y + 116], 32, fill=col)
    icons["moyeos-app-center"] = _finish(img)

    img, d = icon_base(P["accent"])  # Mihomo：猫头（Mihomo 标志性猫脸）
    cat = rgb("#7cc7ff") + (255,)
    # 双耳
    d.polygon([(_s(x), _s(y)) for x, y in
               [(150, 250), (142, 122), (248, 186)]], fill=cat)
    d.polygon([(_s(x), _s(y)) for x, y in
               [(362, 250), (370, 122), (264, 186)]], fill=cat)
    _ellipse(d, [128, 168, 384, 412], fill=cat)  # 脸
    _ellipse(d, [186, 262, 222, 306], fill=rgb("#071c42") + (255,))  # 眼
    _ellipse(d, [290, 262, 326, 306], fill=rgb("#071c42") + (255,))
    _line(d, [(232, 348), (256, 362), (280, 348)], rgb("#071c42") + (255,), 14)
    for x0, x1, y in ((96, 176, 318), (104, 178, 348), (416, 336, 318),
                      (408, 334, 348)):  # 胡须
        _line(d, [(x0, y), (x1, y - 6)], T, 10)
    icons["moyeos-mihomo-manager"] = _finish(img)

    img, d = icon_base(P["accent"])  # Docker：鲸鱼驮集装箱（官方形象）
    whale = rgb("#2496ed") + (255,)
    light = rgb("#7cc7ff") + (255,)
    # 集装箱（背上两层）
    for i in range(3):
        x = 168 + i * 74
        _rr(d, [x, 238, x + 66, 292], 8, fill=light)
    for i in range(2):
        x = 205 + i * 74
        _rr(d, [x, 178, x + 66, 232], 8, fill=T)
    # 鲸身：椭圆主体 + 尾鳍 + 腹部
    _ellipse(d, [104, 268, 408, 392], fill=whale)
    d.polygon([(_s(x), _s(y)) for x, y in
               [(392, 300), (448, 238), (442, 322), (408, 344)]], fill=whale)
    d.polygon([(_s(x), _s(y)) for x, y in
               [(130, 372), (382, 372), (340, 404), (176, 404)]],
              fill=rgb("#0b5fa5") + (255,))
    _ellipse(d, [150, 316, 172, 338], fill=T)  # 眼
    _line(d, [(128, 352), (176, 364)], T, 12)  # 笑口
    pts = [(x, 428 + math.sin(x / 40) * 10) for x in range(104, 409, 6)]
    _line(d, pts, C, 14)  # 水波
    icons["moyeos-docker-manager"] = _finish(img)

    img, d = icon_base(P["ok"])  # AdGuard：绿盾白勾（官方形象）
    shield = [(256, 98), (386, 148), (386, 266), (256, 416), (126, 266),
              (126, 148)]
    d.polygon([(_s(x), _s(y)) for x, y in shield],
              fill=rgb("#2ecc8f") + (255,))
    inner = [(256, 128), (356, 168), (356, 262), (256, 382), (156, 262),
             (156, 168)]
    d.polygon([(_s(x), _s(y)) for x, y in inner],
              fill=rgb("#27ae7c") + (255,))
    _line(d, [(192, 260), (242, 314), (332, 200)], T, 38)
    icons["moyeos-adguard-manager"] = _finish(img)

    img, d = icon_base(P["err"])  # WireGuard：红六边形 + 龙形通路
    pts = [(256 + 148 * math.cos(math.radians(60 * i - 90)),
            256 + 148 * math.sin(math.radians(60 * i - 90))) for i in range(6)]
    d.polygon([(_s(x), _s(y)) for x, y in pts],
              outline=rgb("#ff5a6e") + (255,), width=_s(30))
    # 龙身 S 曲线 + 头 + 翼
    body = [(190, 358), (244, 302), (212, 248), (268, 200), (322, 192)]
    _line(d, body, T, 38)
    d.polygon([(_s(x), _s(y)) for x, y in
               [(322, 192), (368, 156), (360, 226), (330, 224)]], fill=T)  # 龙头
    d.polygon([(_s(x), _s(y)) for x, y in
               [(244, 302), (164, 250), (192, 344)]], fill=C)  # 翼
    _ellipse(d, [336, 182, 352, 198], fill=rgb("#071c42") + (255,))  # 龙眼
    _ellipse(d, [184, 340, 208, 364], fill=C)  # 尾珠
    icons["moyeos-wireguard-manager"] = _finish(img)

    img, d = icon_base(P["accent"])  # 系统设置：齿轮
    for i in range(8):
        a = math.radians(i * 45)
        _line(d, [(256 + 92 * math.cos(a), 256 + 92 * math.sin(a)),
                  (256 + 140 * math.cos(a), 256 + 140 * math.sin(a))], A, 40)
    _ellipse(d, [158, 158, 354, 354], fill=A)
    _ellipse(d, [212, 212, 300, 300], fill=rgb("#071c42") + (255,))
    icons["moyeos-settings"] = _finish(img)

    img, d = icon_base("#93a9c4")  # 回收站：桶 + 盖（自有图标，不用主题绿桶）
    _line(d, [(140, 168), (372, 168)], T, 24)
    _rr(d, [216, 124, 296, 164], 16, outline=T, width=18)
    d.polygon([(_s(x), _s(y)) for x, y in
               [(164, 196), (348, 196), (330, 400), (182, 400)]],
              outline=rgb("#c7d9f2") + (255,), width=_s(22))
    for x in (222, 256, 290):
        _line(d, [(x, 244), (x, 352)], A, 16)
    icons["moyeos-trash"] = _finish(img)

    img, d = icon_base(P["warn"])  # 文件：文件夹
    _rr(d, [112, 176, 244, 228], 18, fill=WARN)
    _rr(d, [104, 204, 408, 384], 28, fill=rgb("#f2b544") + (255,))
    _rr(d, [104, 204, 408, 252], 28, fill=WARN)
    icons["moyeos-files"] = _finish(img)

    img, d = icon_base(P["accent"])  # 浏览器：地球
    _ellipse(d, [114, 114, 398, 398], outline=A, width=20)
    _ellipse(d, [188, 114, 324, 398], outline=A, width=13)
    _line(d, [(114, 256), (398, 256)], A, 13)
    icons["moyeos-browser"] = _finish(img)

    img, d = icon_base(P["accent2"])  # 终端
    _rr(d, [100, 128, 412, 384], 30, fill=rgb("#020a1f") + (255,),
        outline=A, width=12)
    _line(d, [(152, 204), (216, 256), (152, 308)], C, 28)
    _line(d, [(244, 316), (344, 316)], T, 24)
    icons["moyeos-terminal"] = _finish(img)

    img, d = icon_base(P["accent"])  # 启动器菜单
    pts = [(256 - 118 + 236 * t / 100,
            262 + 66 - abs(math.sin(t / 100 * math.pi * 2)) * 114)
           for t in range(101)]
    _line(d, pts, T, 34)
    icons["moyeos-menu"] = _finish(img)
    return icons


def main():
    out = sys.argv[1] if len(sys.argv) > 1 else os.path.join(HERE, "assets")
    os.makedirs(os.path.join(out, "icons"), exist_ok=True)
    for w, h in ((1920, 1080), (1366, 768)):
        p = os.path.join(out, f"moyeos-wallpaper-{w}x{h}.png")
        wallpaper(w, h).save(p, optimize=True)
        print(p)
    for name, img in make_icons().items():
        img.save(os.path.join(out, "icons", name + ".png"), optimize=True)
        print(name)


if __name__ == "__main__":
    main()
