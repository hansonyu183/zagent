"""组合 OIT（可选）、wecom 与 quote 的单进程中心应用。

只使用一个 Hub 根应用、一套 lifespan 和同一个桥 socket。各个人插件得到各自的
临时桥令牌与工具入口，中心库仍分别归 wecom/quote 控制组件所有。
"""
from __future__ import annotations

import os
from contextlib import asynccontextmanager
from pathlib import Path


def install_quote_stack(
    hub,
    socket: Path,
    *,
    contracts: Path | None = None,
    oit_transport=None,
    runtime_transport=None,
    outer=None,
):
    """安装并组合中心组件；contracts 提供时同时保留 OIT 中心与个人桥。"""
    from quote_hub import install as install_quote
    from wecom_hub import install as install_wecom

    socket = Path(socket)
    if contracts is not None and outer is not None:
        raise ValueError("outer cannot be combined with contracts in install_quote_stack")

    if contracts is not None:
        from oit_hub import install as install_oit

        inner = install_oit(
            hub, socket, Path(contracts), oit_transport,
            runtime_transport=runtime_transport,
        )
    else:
        inner = outer or hub

    wecom_app = install_wecom(
        hub, socket, outer=inner, runtime_transport=runtime_transport,
    )
    app = install_quote(
        hub, socket, outer=wecom_app, runtime_transport=runtime_transport,
    )
    wecom_control = wecom_app.state.wecom_control
    quote_control = app.state.quote_control

    # 报价个人桥在 QuoteControl.invoke 中先经过只读送达核验；其他 mark_sent 入口不会绕开。
    # 直接读取同一中心 wecom outbox（无需新增网络接口），核对群、业务键、正文和实际状态。
    def verified_delivery_status(draft):
        entry = wecom_control.store.get_outbox(
            draft["source_msgid"], "quote", draft["roomid"],
        )
        if entry is None:
            return "not_found"
        if entry["body"] != draft["text"]:
            return "content_mismatch"
        return entry["status"]

    quote_control.delivery_status = verified_delivery_status

    # 便于组合部署与验收代码定位控制组件；不向个人运行时暴露这些对象。
    app.state.wecom_control = wecom_control
    app.state.quote_control = quote_control

    @asynccontextmanager
    async def lifespan(current_app):
        async with hub.router.lifespan_context(current_app):
            wecom_control.service.start()
            try:
                yield
            finally:
                quote_control.close()
                wecom_control.close()

    app.router.lifespan_context = lifespan
    return app


def create_app():
    """uvicorn 入口：`quote_hub.combined:create_app`（必须 --factory 且单进程）。"""
    from qwenpaw.hub.control_app import create_hub_app

    socket_value = os.environ.get("QUOTE_STACK_BRIDGE_SOCKET") or os.environ["QUOTE_BRIDGE_SOCKET"]
    contracts_value = os.environ.get("OIT_CONTRACTS")
    return install_quote_stack(
        create_hub_app(),
        Path(socket_value),
        contracts=Path(contracts_value) if contracts_value else None,
    )
