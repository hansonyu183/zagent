"""打包 order 发布 zip（纯标准库）。zip 顶层 order/，含运行文件、README 与 skills/，不含 tests 与 dist。"""
from __future__ import annotations

import tempfile
import zipfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
OUT = HERE / "dist" / "order.zip"


def build(out: Path = OUT) -> Path:
    files = [HERE / "plugin.json", HERE / "main.py", HERE / "README.md"]
    files.extend(sorted((HERE / "order_core").glob("*.py")))
    files.extend(sorted((HERE / "skills").rglob("*.md")))
    out.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="order-build-") as tmp:
        stage = Path(tmp) / "order"
        stage.mkdir()
        for src in files:
            dst = stage / src.relative_to(HERE)
            dst.parent.mkdir(parents=True, exist_ok=True)
            dst.write_bytes(src.read_bytes())
        with zipfile.ZipFile(out, "w", compression=zipfile.ZIP_DEFLATED) as zf:
            for path in sorted(stage.rglob("*")):
                if path.is_file():
                    arcname = (Path("order") / path.relative_to(stage)).as_posix()
                    info = zipfile.ZipInfo.from_file(path, arcname=arcname)
                    info.date_time = (2026, 1, 1, 0, 0, 0)  # 可重复构建
                    zf.writestr(info, path.read_bytes(), compress_type=zipfile.ZIP_DEFLATED)
    return out


if __name__ == "__main__":
    print(build())
