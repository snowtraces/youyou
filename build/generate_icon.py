"""Generate YOUYOU's application icon (run with Python + Pillow)."""
from PIL import Image, ImageDraw

SIZE = 1024
img = Image.new("RGBA", (SIZE, SIZE), (0, 0, 0, 0))
draw = ImageDraw.Draw(img)

# Forest green tile with the YOUYOU deer mark.
tile = Image.new("RGBA", (SIZE, SIZE), (0, 0, 0, 0))
mask = Image.new("L", (SIZE, SIZE), 0)
ImageDraw.Draw(mask).rounded_rectangle((56, 56, 968, 968), radius=232, fill=255)
ImageDraw.Draw(tile).rectangle((0, 0, SIZE, SIZE), fill=(41, 67, 55, 255))
img.paste(tile, (0, 0), mask)
draw = ImageDraw.Draw(img)

# Broad antlers keep their shape at small icon sizes.
cream = (247, 240, 228, 255)
gold = (227, 177, 114, 255)
draw.line([(512, 360), (405, 220), (424, 84)], fill=cream, width=42, joint="curve")
draw.line([(405, 220), (286, 200), (220, 112)], fill=cream, width=42, joint="curve")
draw.line([(405, 220), (498, 176), (482, 82)], fill=cream, width=42, joint="curve")
draw.line([(512, 360), (619, 220), (600, 84)], fill=cream, width=42, joint="curve")
draw.line([(619, 220), (738, 200), (804, 112)], fill=cream, width=42, joint="curve")
draw.line([(619, 220), (526, 176), (542, 82)], fill=cream, width=42, joint="curve")

# A single warm face with a simple, readable expression.
draw.ellipse((352, 254, 672, 700), fill=gold)
draw.polygon([(352, 370), (274, 500), (367, 550)], fill=gold)
draw.polygon([(672, 370), (750, 500), (657, 550)], fill=gold)
draw.ellipse((416, 390, 452, 426), fill=cream)
draw.ellipse((572, 390, 608, 426), fill=cream)
draw.line([(412, 476), (512, 526), (612, 476)], fill=(41, 67, 55, 255), width=28, joint="curve")
draw.line([(474, 575), (512, 599), (550, 575)], fill=(41, 67, 55, 255), width=22, joint="curve")

img.save("build/appicon.png")
img.resize((256, 256), Image.Resampling.LANCZOS).save("build/windows/icon.ico", sizes=[(256, 256), (128, 128), (64, 64), (48, 48), (32, 32), (16, 16)])
print("generated build/appicon.png and build/windows/icon.ico")
