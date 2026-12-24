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

    def make(self, paths, resources=None, routes=None):
        session = {
            "routes": self.routes if routes is None else routes,
            "permissions": {
                "resources": self.resources if resources is None else resources
            },
        }
        doc = {
            "components": {"schemas": {}},
            "paths": {"/api/v1" + path: ops for path, ops in paths.items()},
        }
        return catalog.Catalog(doc, session)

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
