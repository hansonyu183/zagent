"""Build the employee channel with the host's matching Mattermost descriptor."""

import json
import sys
from pathlib import Path
from zipfile import ZipFile

source, output, socket = sys.argv[1:]
with ZipFile(source) as official, ZipFile(output, "w") as package:
    manifest = json.loads(official.read("mattermost/plugin.json"))
    if (manifest["id"], manifest["version"]) != ("mattermost", "0.1.2"):
        raise ValueError("Expected Mattermost 0.1.2")
    manifest.update(version="0.2.0", description="ZAgent 员工交流频道")
    manifest["optional_dependencies"]["transport"] = ["httpx>=0.27.0"]
    descriptor = json.loads(official.read("mattermost/channel.json"))
    descriptor["entrypoint"].update(module="employee_driver", qualname="EmployeeDriver")
    descriptor["capabilities"] = ["channel.generic.v1"]
    package.writestr("mattermost/plugin.json", json.dumps(manifest))
    package.writestr("mattermost/channel.json", json.dumps(descriptor))
    driver = Path(__file__).with_name("employee_driver.py").read_text()
    package.writestr(
        "mattermost/employee_driver.py",
        driver.replace('"__HUB_SOCKET__"', repr(socket)),
    )
