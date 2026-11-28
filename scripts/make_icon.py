"""Draw the Guiliu icon and its Windows and browser variants."""

from pathlib import Path

from PIL import Image, ImageDraw

ROOT = Path(__file__).resolve().parent.parent
ICON_DIR = ROOT / "src-tauri" / "icons"
EXTENSION_DIR = ROOT / "extension"

OUTLINE = "#446375"
TILE = "#142b3c"
STREAM = "#62c7bc"
ARROW = "#b3f8de"
SIZE = 1024


def stroke(draw: ImageDraw.ImageDraw, points, width: int, fill: str) -> None:
    draw.line(points, fill=fill, width=width, joint="curve")
    radius = width / 2
    for x, y in (points[0], points[-1]):
        draw.ellipse((x - radius, y - radius, x + radius, y + radius), fill=fill)


def draw_icon(size: int) -> Image.Image:
    img = Image.new("RGBA", (size, size), (0, 0, 0, 0))
    draw = ImageDraw.Draw(img)
    pad = size * 0.045
    draw.rounded_rectangle((pad, pad, size - pad, size - pad), radius=size * 0.225,
                           fill=TILE, outline=OUTLINE, width=round(size * 0.027))

    # Two side streams join a single download arrow. Rounded endpoints and an
    # open gap above the landing bar keep the mark readable at 16px.
    for side in (1, -1):
        branch = [(0.50 + side * x, y) for x, y in
                  [(0.216, 0.296), (0.147, 0.296), (0.108, 0.319),
                   (0.058, 0.385), (0.030, 0.415), (0, 0.43)]]
        stroke(draw, [(x * size, y * size) for x, y in branch], round(size * 0.078), STREAM)
    stroke(draw, [(size * 0.50, size * y) for y in (0.238, 0.624)], round(size * 0.094), ARROW)
    stroke(draw, [(size * x, size * y) for x, y in [(0.38, 0.555), (0.50, 0.674), (0.62, 0.555)]],
           round(size * 0.094), ARROW)
    stroke(draw, [(size * x, size * 0.812) for x in (0.30, 0.70)], round(size * 0.068), STREAM)
    return img


def main() -> None:
    ICON_DIR.mkdir(parents=True, exist_ok=True)
    master = draw_icon(SIZE)
    master.save(ICON_DIR / "icon.png")
    sizes = [16, 24, 32, 48, 64, 128, 256]
    master.save(ICON_DIR / "icon.ico", sizes=[(s, s) for s in sizes])
    for s in (32, 128, 256):
        icon = master.resize((s, s), Image.LANCZOS)
        icon.save(ICON_DIR / f"{s}x{s}.png")
        if s in (32, 128):
            icon.save(EXTENSION_DIR / f"icon{s}.png")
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
