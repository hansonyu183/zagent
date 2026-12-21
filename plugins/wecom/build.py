"""打包 wecom 发布 zip（纯标准库，跨平台，无需外部 zip 命令或额外依赖）。

布局与仓库插件规范一致：zip 顶层目录为 wecom/，只包含运行所需文件与 README.md，
不包含 tests/、__pycache__/、dist/ 或本机配置。
"""
from __future__ import annotations

import tempfile
import zipfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
OUT = HERE / "dist" / "wecom.zip"


def build(out: Path = OUT) -> Path:
    files = [HERE / "plugin.json", HERE / "main.py", HERE / "README.md"]
    files.extend(sorted((HERE / "wecom_core").glob("*.py")))
    out.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="wecom-build-") as tmp:
        stage = Path(tmp) / "wecom"
        stage.mkdir()
        for src in files:
            dst = stage / src.relative_to(HERE)
            dst.parent.mkdir(parents=True, exist_ok=True)
            dst.write_bytes(src.read_bytes())
        with zipfile.ZipFile(out, "w", compression=zipfile.ZIP_DEFLATED) as zf:
            for path in sorted(stage.rglob("*")):
                if path.is_file():
                    arcname = (Path("wecom") / path.relative_to(stage)).as_posix()
                    info = zipfile.ZipInfo.from_file(path, arcname=arcname)
                    info.date_time = (2026, 1, 1, 0, 0, 0)  # 可重复构建
                    zf.writestr(info, path.read_bytes(), compress_type=zipfile.ZIP_DEFLATED)
    return out


if __name__ == "__main__":
    print(build())
