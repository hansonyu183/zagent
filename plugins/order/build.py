"""打包 order：个人 order/、中心 order_hub/ 与调用桥，不含 tests/dist。"""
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
    files.extend(sorted((HERE / "docs").glob("*.md")))
    hub_files = sorted((HERE / "order_hub").glob("*"))
    bridge = HERE.parent.parent / "packages" / "personal_bridge" / "__init__.py"
    out.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="order-build-") as tmp:
        stage = Path(tmp)
        for src in files:
            dst = stage / "order" / src.relative_to(HERE)
            dst.parent.mkdir(parents=True, exist_ok=True)
            dst.write_bytes(src.read_bytes())
        for src in hub_files:
            if src.is_file():
                dst = stage / "order_hub" / src.name
                dst.parent.mkdir(parents=True, exist_ok=True)
                dst.write_bytes(src.read_bytes())
        dst = stage / "personal_bridge" / "__init__.py"
        dst.parent.mkdir(parents=True, exist_ok=True)
        dst.write_bytes(bridge.read_bytes())
        with zipfile.ZipFile(out, "w", compression=zipfile.ZIP_DEFLATED) as zf:
            for path in sorted(stage.rglob("*")):
                if path.is_file():
                    arcname = path.relative_to(stage).as_posix()
                    info = zipfile.ZipInfo.from_file(path, arcname=arcname)
                    info.date_time = (2026, 1, 1, 0, 0, 0)  # 可重复构建
                    zf.writestr(info, path.read_bytes(), compress_type=zipfile.ZIP_DEFLATED)
    return out


if __name__ == "__main__":
    print(build())
