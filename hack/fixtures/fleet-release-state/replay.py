# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Prepare a disposable root and run its OpenTofu replay on loopback."""

import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import socket
import subprocess
import sys

from stub import TOKEN, google_stub

INPUTS = {
    "project_id": "example-project",
    "location": "us-central1-a",
    "cluster_name": "dcf-aaaaaaaaaaaaaaaaaaaaaaaaaa",
    "cluster_uid": "11111111-1111-1111-1111-111111111111",
    "ownership_nonce": "bbbbbbbbbbbbbbbbbbbbbbbbbb",
    "data_class": "retained",
    "network": None,
    "subnetwork": None,
    "spot": False,
    "database_machine_type": "n2-standard-4",
    "database_node_count": 3,
    "services_machine_type": "t2d-standard-4",
    "services_node_count": 3,
}

KEY = '''
key_provider "pbkdf2" "fixture" {
  passphrase = "devicechain-synthetic-fleet-release-state"
}
method "aes_gcm" "fixture" {
  keys = key_provider.pbkdf2.fixture
}
state { method = method.aes_gcm.fixture }
plan { method = method.aes_gcm.fixture }
'''

MODULE = Path("deploy/opentofu/modules/gke-cluster")
PROVIDER = "registry.opentofu.org/hashicorp/google"


def write_json(path, value):
    path.write_text(json.dumps(value, indent=2, sort_keys=True) + "\n", encoding="utf-8", newline="\n")


BACKEND_ONLY = re.compile(r'terraform\s*\{\s*backend\s+"[a-z]+"\s*\{[^{}]*\}\s*\}')


def check_backend_only(path):
    """The replay has no backend; refuse a backend.tf that declares anything else it would drop."""
    text = re.sub(r"(?m)^\s*(#|//).*$", "", path.read_text(encoding="utf-8"))
    if not BACKEND_ONLY.fullmatch(text.strip()):
        raise ValueError(f"{path}: backend.tf must hold only the backend block; the replay leaves the file out")


def copy_config(source, destination):
    destination.mkdir(parents=True)
    for path in source.iterdir():
        if path.name == "backend.tf":
            check_backend_only(path)
        elif path.name.endswith((".tf", ".tf.json")) or path.name in {".terraform.lock.hcl", "wait-for-cluster-operations.sh"}:
            shutil.copyfile(path, destination / path.name)


def environment(work):
    home = work / "home"
    home.mkdir(exist_ok=True)
    return {
        "HOME": str(home),
        "PATH": os.environ["PATH"],
        "TF_CLI_CONFIG_FILE": str(work / "tofu.rc"),
        "TF_ENCRYPTION": KEY,
        "TF_IN_AUTOMATION": "1",
        "GOOGLE_OAUTH_ACCESS_TOKEN": TOKEN,
        "CHECKPOINT_DISABLE": "1",
    }


def tofu(root, env, *args, output=None, plan=False):
    cmd = ["tofu", f"-chdir={root}", *args]
    try:
        result = subprocess.run(cmd, env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=90)
    except subprocess.TimeoutExpired as expired:
        # Show what the stuck command was doing: its own partial output, last lines only.
        for stream in (expired.stdout, expired.stderr):
            if stream:
                sys.stderr.buffer.write(b"\n".join(stream.splitlines()[-60:]) + b"\n")
        raise
    if result.returncode not in ((0, 2) if plan else (0,)):
        sys.stderr.buffer.write(result.stdout)
        sys.stderr.buffer.write(result.stderr)
        raise ValueError(f"{root.name}: OpenTofu {args[0]} exited {result.returncode}")
    if output is not None:
        output.write_bytes(result.stdout)
    return result


def loopback_only():
    return sys.platform == "linux" and {name for _, name in socket.if_nameindex()} == {"lo"}


def isolation_command():
    if loopback_only():
        return []
    if sys.platform != "linux":
        raise ValueError("fleet replay requires an isolated Linux network namespace")
    candidates = [
        ["unshare", "--user", "--map-root-user", "--net", "sh", "-c", 'ip link set lo up && exec "$@"', "sh"],
        ["sudo", "-n", "unshare", "--net", "bash", "-c",
         'ip link set lo up && exec setpriv --reuid "$1" --regid "$2" --init-groups "${@:3}"',
         "bash", str(os.getuid()), str(os.getgid())],
    ]
    # The privileged fallback enters a fresh namespace, then drops back to the caller.
    for command in candidates:
        if shutil.which(command[0]) and subprocess.run(
            [*command, "true"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=10,
        ).returncode == 0:
            return command
    raise ValueError("could not establish a loopback-only Linux network namespace (unshare)")


def init_root(root, env):
    config = Path(env["TF_CLI_CONFIG_FILE"])
    cache = os.getenv("TF_PLUGIN_CACHE_DIR")
    config.write_text("", encoding="utf-8")
    if cache and Path(cache).is_dir():
        lock = (root / ".terraform.lock.hcl").read_text(encoding="utf-8")
        pin = re.search(r'^  version\s*=\s*"([^"]+)"', lock, re.MULTILINE)
        platform = json.loads(tofu(root, env, "version", "-json").stdout)["platform"]
        if pin and (Path(cache) / PROVIDER / pin[1] / platform).is_dir():
            config.write_text(
                "provider_installation {\n"
                f"  filesystem_mirror {{ path = {json.dumps(Path(cache).resolve().as_posix())} }}\n"
                "}\n",
                encoding="utf-8",
            )
        else:
            env = dict(env, TF_PLUGIN_CACHE_DIR=cache)
    tofu(root, env, "init", "-backend=false", "-input=false", "-lockfile=readonly", "-no-color")


def collect_plan(mode, root, work, fixture):
    env = environment(work)
    state = root / "terraform.tfstate"
    inputs_path = fixture / "inputs.vars.json"
    if mode == "capture":
        fixture.mkdir()
        write_json(inputs_path, INPUTS)
    else:
        shutil.copyfile(fixture / "cluster.state.json", state)
    inputs = json.loads(inputs_path.read_bytes())
    with google_stub(inputs, capture=mode == "capture") as endpoint:
        # A non-default universe domain makes the provider skip its "who am I" call to
        # openidconnect.googleapis.com, which would otherwise retry a refused DNS lookup for
        # minutes in the offline namespace. Both APIs the roots plan against have custom endpoints.
        write_json(root / "fixture_override.tf.json", {"provider": {"google": {
            "universe_domain": "stub.invalid",
            "container_custom_endpoint": f"{endpoint}/v1/",
            "compute_custom_endpoint": f"{endpoint}/compute/v1/",
        }}})
        if mode == "capture":
            tofu(root, env, "apply", "-auto-approve", "-input=false", "-no-color", f"-var-file={inputs_path}")
            shutil.copyfile(state, fixture / "cluster.state.json")
            state_outputs = json.loads(tofu(root, env, "output", "-json").stdout)
            write_json(fixture / "outputs.json", {key: data["value"] for key, data in state_outputs.items()})
        plan = root / "replay.tfplan"
        result = tofu(root, env, "plan", "-refresh=false", "-input=false", "-no-color",
                      "-detailed-exitcode", f"-var-file={inputs_path}", f"-out={plan}", plan=True)
        plan_json = root / "replay.json"
        tofu(root, env, "show", "-json", str(plan), output=plan_json)
    if mode == "capture":
        changes = json.loads(plan_json.read_bytes())["resource_changes"]
        write_json(fixture / "addresses.json", sorted(change["address"] for change in changes))
    return plan_json, result.returncode


def replay(mode, root, work, fixture, judge):
    if not loopback_only():
        raise ValueError("fleet replay worker has network interfaces other than loopback")
    plan_json, status = collect_plan(mode, root, work, fixture)
    verdict = "negative" if mode == "negative" else "plan"
    if subprocess.run([str(judge), verdict, str(fixture), str(plan_json), str(status)]).returncode:
        raise ValueError(f"{root.name}: {mode} failed")
    marker = work / "verified"
    marker.mkdir(exist_ok=True)
    (marker / f"{mode}-{root.name}").write_text("ok\n", encoding="utf-8")
    if mode != "negative":
        print(f"{root.name}: {mode} passed (plan exit 0, three no-op resources, four matching outputs)", flush=True)


def run(mode, repo, work, fixture, judge, tag, commit, tofu_version, google, *roots):
    isolation = isolation_command()
    source = work / "tagged" if mode == "capture" else repo
    if mode == "capture":
        source.mkdir()
        with subprocess.Popen(["git", "archive", commit, str(MODULE),
                               *(f"deploy/fleet/{root}" for root in roots)], cwd=repo, stdout=subprocess.PIPE) as archive:
            subprocess.run(["tar", "-xf", "-", "-C", str(source)], stdin=archive.stdout, check=True)
            if archive.wait() != 0:
                raise ValueError(f"could not extract fleet roots from {tag}")
        fixture.mkdir()

    def prepare(root_name, purpose):
        tree = work / purpose
        module = tree / MODULE
        if not module.exists():
            copy_config(source / MODULE, module)
        relative = Path("deploy/fleet") / root_name
        root = tree / relative
        copy_config(source / relative, root)
        env = environment(work)
        init_root(root, env)
        if purpose == "capture":
            versions = json.loads(tofu(root, env, "version", "-json").stdout)
            if versions["terraform_version"] != tofu_version or versions["provider_selections"][PROVIDER] != google:
                raise ValueError(f"{root_name}: capture must use {tag}'s OpenTofu {tofu_version} and Google {google}")
        return root

    def verify(root, purpose):
        subprocess.run(
            [*isolation, "env", f"PATH={os.environ['PATH']}",
             sys.executable, "-B", __file__, "worker", purpose,
             str(root), str(work), str(fixture / root.name), str(judge)],
            env=environment(work), check=True,
        )

    for name in roots:
        verify(prepare(name, mode), mode)
    if mode == "capture":
        write_json(fixture / "manifest.json", {
            "tag": tag,
            "commit": commit,
            "opentofu": tofu_version,
            "google": google,
            "roots": {name: {path.name: hashlib.sha256(path.read_bytes()).hexdigest()
                             for path in (fixture / name).iterdir()} for name in roots},
        })
    else:
        root = prepare("gke-gcs", "negative")
        main = root / "main.tf"
        old = "  database_node_count   = var.database_node_count"
        config, count = re.subn(f"^{re.escape(old)}$", old + " + 1", main.read_text(encoding="utf-8"), flags=re.MULTILINE)
        if count != 1:
            raise ValueError("negative control: expected exactly one database_node_count assignment")
        main.write_text(config, encoding="utf-8")
        verify(root, "negative")


if __name__ == "__main__":
    try:
        if sys.argv[1] == "worker":
            replay(sys.argv[2], *map(Path, sys.argv[3:]))
        else:
            mode, repo, work, fixture, judge, *args = sys.argv[1:]
            run(mode, *map(Path, (repo, work, fixture, judge)), *args)
    except (KeyError, OSError, ValueError, subprocess.SubprocessError) as error:
        sys.exit(f"FAIL: {error}")
