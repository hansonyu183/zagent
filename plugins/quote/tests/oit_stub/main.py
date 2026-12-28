"""报价模拟联验夹具：在 oit_apis / oit_call 工具边界返回合成主数据与价格。

仅测试使用，不是真实 oit 插件；不访问网络、不保存任何状态。
- 合成商品A：唯一命中 PA，cust-synth-1 专属价 10.0
- 合成商品B：两个候选（歧义场景）
- 合成商品C：唯一命中 PC，但无客户专属价（待人工定价场景）
"""
from __future__ import annotations

import json

from qwenpaw.plugins.tools import ToolResult, ToolSpec

PRODUCTS = {
    "合成商品A": [{"id": "PA", "name": "合成商品A", "unit": "桶"}],
    "合成商品B": [{"id": "PB1", "name": "合成商品B-1", "unit": "件"},
                 {"id": "PB2", "name": "合成商品B-2", "unit": "件"}],
    "合成商品C": [{"id": "PC", "name": "合成商品C", "unit": "箱"}],
}
PRICES = {("cust-synth-1", "PA"): 10.0}


def _result(obj) -> ToolResult:
    return ToolResult.text(json.dumps(obj, ensure_ascii=False))


def register(context):
    async def apis_handler(ctx, arguments):
        keyword = arguments.get("keyword", "")
        return _result({"apis": [
            {"name": "find_product", "description": "商品主数据查询", "path": "/synth/product"},
            {"name": "get_price", "description": "客户专属价查询", "path": "/synth/price"},
        ], "keyword": keyword})

    async def call_handler(ctx, arguments):
        action = arguments.get("action")
        if action == "find_product":
            return _result({"candidates": PRODUCTS.get(arguments.get("keyword"), [])})
        if action == "get_price":
            key = (arguments.get("customer_id"), arguments.get("product_id"))
            price = PRICES.get(key)
            return _result({"customer_id": key[0], "product_id": key[1],
                            "unit_price": price, "price_basis": "stub:/synth/price"})
        return _result({"error": "unknown_action"}, is_error=True)

    context.register_tool(ToolSpec(
        name="oit_apis", description="（模拟）查找 OIT 接口", enabled=True,
        input_schema={"type": "object", "properties": {"keyword": {"type": "string"}},
                      "additionalProperties": False},
        handler=apis_handler,
    ))
    context.register_tool(ToolSpec(
        name="oit_call", description="（模拟）调用 OIT 接口", enabled=True,
        input_schema={"type": "object", "properties": {
            "action": {"type": "string"}, "keyword": {"type": "string"},
            "customer_id": {"type": "string"}, "product_id": {"type": "string"},
        }, "required": ["action"], "additionalProperties": False},
        handler=call_handler,
    ))


class _Plugin:
    def register(self, context):
        register(context)


plugin = _Plugin()
