"""Draws the Guiliu app icon: an amber tile with a download arrow over three
converging streams. Run from the repo root: python scripts/make_icon.py
"""

from pathlib import Path

from PIL import Image, ImageDraw

ROOT = Path(__file__).resolve().parent.parent
ICON_DIR = ROOT / "src-tauri" / "icons"

AMBER = (232, 176, 75, 255)
INK = (26, 20, 8, 255)
SIZE = 1024


def rounded(draw: ImageDraw.ImageDraw, box, radius, fill):
    draw.rounded_rectangle(box, radius=radius, fill=fill)


def draw_icon(size: int) -> Image.Image:
    img = Image.new("RGBA", (size, size), (0, 0, 0, 0))
    d = ImageDraw.Draw(img)
    pad = int(size * 0.055)
    rounded(d, (pad, pad, size - pad, size - pad), int(size * 0.22), AMBER)

    cx = size / 2
    # Three streams narrowing toward the arrow, suggesting converging flows.
    for i, spread in enumerate((0.30, 0.22, 0.14)):
        y = size * (0.30 + i * 0.075)
        half = size * spread
        width = int(size * 0.035)
        d.line([(cx - half, y), (cx + half, y)], fill=(*INK[:3], 90 - i * 20), width=width)

    # Arrow shaft + head.
    shaft_top = size * 0.30
    shaft_bottom = size * 0.60
    d.rounded_rectangle(
        (cx - size * 0.035, shaft_top, cx + size * 0.035, shaft_bottom),
        radius=int(size * 0.035),
        fill=INK,
    )
    head_y = size * 0.58
    d.polygon(
        [
            (cx - size * 0.16, head_y),
            (cx + size * 0.16, head_y),
            (cx, size * 0.80),
        ],
        fill=INK,
    )

    # Base line: the "sink" the streams flow into.
    d.rounded_rectangle(
        (cx - size * 0.20, size * 0.845, cx + size * 0.20, size * 0.875),
        radius=int(size * 0.015),
        fill=(*INK[:3], 160),
    )
    return img


def main() -> None:
    ICON_DIR.mkdir(parents=True, exist_ok=True)
    master = draw_icon(SIZE)
    master.save(ICON_DIR / "icon.png")
    sizes = [16, 24, 32, 48, 64, 128, 256]
    master.save(ICON_DIR / "icon.ico", sizes=[(s, s) for s in sizes])
    for s in (32, 128, 256):
        master.resize((s, s), Image.LANCZOS).save(ICON_DIR / f"{s}x{s}.png")
    master.resize((256, 256), Image.LANCZOS).save(ICON_DIR / "128x128@2x.png")
    # SquareStoreLogo assets are required by the Windows bundle manifest.
    for name, s in (("Square30x30Logo.png", 30), ("Square44x44Logo.png", 44),
                    ("Square71x71Logo.png", 71), ("Square89x89Logo.png", 89),
                    ("Square107x107Logo.png", 107), ("Square142x142Logo.png", 142),
                    ("Square150x150Logo.png", 150), ("Square284x284Logo.png", 284),
                    ("Square310x310Logo.png", 310), ("StoreLogo.png", 50)):
        master.resize((s, s), Image.LANCZOS).save(ICON_DIR / name)
    print("icons written to", ICON_DIR)


if __name__ == "__main__":
    main()
