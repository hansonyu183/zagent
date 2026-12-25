import importlib.util
import unittest
from pathlib import Path


SPEC = importlib.util.spec_from_file_location(
    "oit_catalog_under_test", Path(__file__).parents[1] / "oit_hub" / "catalog.py"
)
catalog = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(catalog)


def operation(rule=None, body=None):
    result = {
        "description": "synthetic operation",
        "parameters": [],
        "responses": {"200": {"description": "ok"}},
    }
    if rule is not None:
        result["x-online-permissions"] = rule
    if body is not None:
        result["requestBody"] = {
            "content": {"application/json": {"schema": body}}
        }
    return result


def rights(read=True, write=True, **operations):
    return {
        "read": read,
        "write": write,
        "operations": operations,
    }


class CatalogTest(unittest.TestCase):
    def setUp(self):
        self.routes = {
            "voucher:AA": "sup/v_aa",
            "voucher:AB": "sup/v_ab",
            "voucher:BB": "eba/v_bb",
        }
        self.resources = {
            "voucher-type-AA": rights(write=False),
            "voucher-type-AB": rights(send=True, withdraw=True),
            "voucher-type-BB": rights(query=True, create=True, calculate=True),
        }

    def make(self, paths, resources=None, routes=None, schemas=None):
        session = {
            "routes": self.routes if routes is None else routes,
            "permissions": {
                "resources": self.resources if resources is None else resources
            },
        }
        doc = {
            "components": {"schemas": schemas or {}},
            "paths": {"/api/v1" + path: ops for path, ops in paths.items()},
        }
        return catalog.Catalog(doc, session)

    @staticmethod
    def quote_create_operation():
        return operation(body={
            "type": "object",
            "properties": {"values": {"oneOf": [
                {"$ref": "#/components/schemas/QuoteCreateValues"},
                {"$ref": "#/components/schemas/DetailCreateValues"},
            ]}},
            "required": ["values"],
            "additionalProperties": False,
        })

    @staticmethod
    def create_schemas():
        return {
            "QuoteCreateValues": {
                "type": "object",
                "properties": {
                    "customerId": {"type": "string"},
                    "productId": {"type": "string"},
                    "spec": {"type": "string"},
                    "unitPriceYuan": {"type": "string"},
                    "buckets": {"type": "integer", "minimum": 1, "maximum": 250},
                },
                "required": ["customerId", "productId", "spec", "unitPriceYuan", "buckets"],
                "additionalProperties": False,
            },
            "DetailCreateValues": {
                "type": "object",
                "properties": {"lines": {"type": "array", "items": {
                    "type": "object",
                    "properties": {
                        "productId": {"type": "string"},
                        "quantity": {"type": "number"},
                    },
                    "required": ["productId", "quantity"],
                    "additionalProperties": False,
                }}},
                "required": ["lines"],
                "additionalProperties": False,
            },
        }

    def test_explicit_rule_supports_non_hardcoded_voucher_code(self):
        result = self.make({
            "/eba/v_bb/by-number/{number}": {
                "get": operation({"allVouchers": ["BB"], "action": "A"})
            }
        })
        self.assertIn(("GET", "/eba/v_bb/by-number/{number}"), result.entries)

    def test_route_permissions_do_not_require_extension(self):
        result = self.make({
            "/eba/v_bb/by-number/{number}": {"get": operation()},
            "/eba/v_bb": {
                "post": operation(body={
                    "type": "object",
                    "properties": {"quantity": {"type": "number"}},
                    "required": ["quantity"],
                    "additionalProperties": False,
                })
            },
            "/eba/v_bb/calculate": {"post": operation()},
        })
        self.assertEqual({
            ("GET", "/eba/v_bb/by-number/{number}"),
            ("POST", "/eba/v_bb"),
            ("POST", "/eba/v_bb/calculate"),
        }, set(result.entries))
        template, path = result.resolve({
            "method": "POST",
            "path": "/eba/v_bb",
            "body": {"quantity": 3},
        })
        self.assertEqual("/eba/v_bb", template)
        self.assertEqual("/eba/v_bb", path)
        self.assertEqual(
            ("/eba/v_bb/calculate", "/eba/v_bb/calculate"),
            result.resolve({"method": "POST", "path": "/eba/v_bb/calculate"}),
        )

    def test_missing_permissions_deny_each_operation(self):
        paths = {
            "/eba/v_bb/by-number/{number}": {"get": operation()},
            "/eba/v_bb": {"post": operation()},
            "/eba/v_bb/calculate": {"post": operation()},
        }
        cases = [
            (rights(write=True, query=True, create=True, calculate=True, read=False),
             {("POST", "/eba/v_bb"), ("POST", "/eba/v_bb/calculate")}),
            (rights(read=True, write=False, query=True, create=True, calculate=True),
             {("GET", "/eba/v_bb/by-number/{number}")}),
            (rights(read=True, write=True, query=True, create=False, calculate=True),
             {("GET", "/eba/v_bb/by-number/{number}"),
              ("POST", "/eba/v_bb/calculate")}),
            (rights(read=True, write=True, query=True, create=True, calculate=False),
             {("GET", "/eba/v_bb/by-number/{number}"), ("POST", "/eba/v_bb")}),
        ]
        for resource, expected in cases:
            with self.subTest(resource=resource):
                result = self.make(paths, resources={"voucher-type-BB": resource})
                self.assertEqual(expected, set(result.entries))

    def test_quote_cannot_be_inferred_from_create_calculate_or_write(self):
        paths = {"/eba/v_bb/quote": {"post": operation(body={
            "type": "object",
            "properties": {
                "customerId": {"type": "string"},
                "productId": {"type": "string"},
            },
            "required": ["customerId", "productId"],
            "additionalProperties": False,
        })}}
        result = self.make(paths, resources={
            "voucher-type-BB": rights(write=True, create=True, calculate=True),
        })
        self.assertEqual({}, result.entries)
        detail = result.search({"path": "/eba/v_bb/quote", "detail": True})
        self.assertEqual([], detail["apis"])
        self.assertTrue(detail["gaps"])
        with self.assertRaises(catalog.Refused):
            result.resolve({
                "method": "POST",
                "path": "/eba/v_bb/quote",
                "body": {"customerId": "customer-synth", "productId": "product-synth"},
            })

    def test_quote_detail_and_call_use_the_same_explicit_permission(self):
        paths = {"/eba/v_bb/quote": {"post": operation(body={
            "type": "object",
            "properties": {
                "customerId": {"type": "string"},
                "productId": {"type": "string"},
            },
            "required": ["customerId", "productId"],
            "additionalProperties": False,
        })}}
        result = self.make(paths, resources={
            "voucher-type-BB": rights(write=True, quote=True),
        })
        detail = result.search({"path": "/eba/v_bb/quote", "detail": True})
        self.assertEqual(1, len(detail["apis"]))
        request_schema = detail["apis"][0]["requestBody"]["content"][
            "application/json"
        ]["schema"]
        self.assertEqual(["customerId", "productId"], request_schema["required"])
        self.assertEqual(
            ("/eba/v_bb/quote", "/eba/v_bb/quote"),
            result.resolve({
                "method": "POST",
                "path": "/eba/v_bb/quote",
                "body": {"customerId": "customer-synth", "productId": "product-synth"},
            }),
        )

    def test_create_exposes_and_accepts_quote_and_original_detail_forms(self):
        paths = {"/eba/v_bb": {"post": self.quote_create_operation()}}
        result = self.make(paths, schemas=self.create_schemas())
        detail = result.search({"path": "/eba/v_bb", "detail": True})
        forms = detail["apis"][0]["requestBody"]["content"]["application/json"][
            "schema"
        ]["properties"]["values"]["oneOf"]
        self.assertEqual(2, len(forms))
        self.assertEqual({
            "customerId", "productId", "spec", "unitPriceYuan", "buckets",
        }, set(forms[0]["required"]))
        self.assertEqual("string", forms[0]["properties"]["unitPriceYuan"]["type"])
        self.assertEqual(1, forms[0]["properties"]["buckets"]["minimum"])
        self.assertEqual(250, forms[0]["properties"]["buckets"]["maximum"])
        self.assertEqual(["lines"], forms[1]["required"])
        for values in (
            {
                "customerId": "customer-synth",
                "productId": "product-synth",
                "spec": "synthetic-spec",
                "unitPriceYuan": "12.3400",
                "buckets": 3,
            },
            {"lines": [{"productId": "product-synth", "quantity": 3}]},
        ):
            with self.subTest(values=values):
                self.assertEqual(
                    ("/eba/v_bb", "/eba/v_bb"),
                    result.resolve({
                        "method": "POST", "path": "/eba/v_bb", "body": {"values": values},
                    }),
                )

    def test_create_forms_remain_denied_without_create_permission(self):
        result = self.make(
            {"/eba/v_bb": {"post": self.quote_create_operation()}},
            resources={"voucher-type-BB": rights(write=True, quote=True)},
            schemas=self.create_schemas(),
        )
        self.assertEqual([], result.search({"path": "/eba/v_bb", "detail": True})["apis"])
        with self.assertRaises(catalog.Refused):
            result.resolve({
                "method": "POST",
                "path": "/eba/v_bb",
                "body": {"values": {"lines": []}},
            })

    def test_unknown_action_and_ambiguous_route_are_denied(self):
        result = self.make({
            "/eba/v_bb/approve": {"post": operation()},
            "/eba/v_bb/by-number/{number}": {"get": operation()},
        })
        self.assertNotIn(("POST", "/eba/v_bb/approve"), result.entries)
        ambiguous = dict(self.routes, **{"voucher:BC": "eba/v_bb"})
        result = self.make(
            {"/eba/v_bb/by-number/{number}": {"get": operation()}}, routes=ambiguous
        )
        self.assertEqual({}, result.entries)

    def test_malformed_explicit_codes_are_denied_without_crashing(self):
        for codes in ([["BB"]], [{"code": "BB"}], [None], ["BB", "BB"]):
            with self.subTest(codes=codes):
                result = self.make({
                    "/eba/v_bb/by-number/{number}": {
                        "get": operation({"allVouchers": codes, "action": "A"})
                    }
                })
                self.assertEqual({}, result.entries)

    def test_existing_workflow_rule_remains_available(self):
        result = self.make({
            "/sup/v_ab/{id}/send": {
                "post": operation({
                    "allVouchers": ["AA", "AB"],
                    "requiredActions": {"AA": "A", "AB": "A"},
                    "anyOfActions": {"AB": "BU"},
                })
            }
        })
        self.assertIn(("POST", "/sup/v_ab/{id}/send"), result.entries)

    def test_gaps_do_not_claim_only_aa_ab_are_covered(self):
        result = self.make({}).search({})
        self.assertNotIn("AA、AB", result["gaps"][0])
        self.assertIn("权限映射", result["gaps"][0])


if __name__ == "__main__":
    unittest.main()
