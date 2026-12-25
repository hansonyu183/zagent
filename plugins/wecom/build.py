"""打包 wecom 发布 zip（纯标准库，跨平台，无需外部 zip 命令或额外依赖）。

zip 包含个人插件 wecom/、受信 Hub 组件 wecom_hub/ 与共享个人调用桥 personal_bridge/。
宿主安装只加载 wecom/；中心组件由管理员单独部署到 Hub。不包含 tests/、__pycache__/、dist/ 或本机配置。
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
    hub_files = sorted((HERE / "wecom_hub").glob("*"))
    bridge = HERE.parent.parent / "packages" / "personal_bridge" / "__init__.py"
    out.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="wecom-build-") as tmp:
        stage = Path(tmp)
        for src in files:
            dst = stage / "wecom" / src.relative_to(HERE)
            dst.parent.mkdir(parents=True, exist_ok=True)
            dst.write_bytes(src.read_bytes())
        for src in hub_files:
            if src.is_file():
                dst = stage / "wecom_hub" / src.name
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
