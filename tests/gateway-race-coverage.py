"""核对网关普通与竞态两轮的用例覆盖。"""

import json
from pathlib import Path
import subprocess
import sys


# gVisor 在少核机器的竞态检测下会忙等，这些端到端用例由普通轮覆盖。
RACE_EXCEPTIONS = (
    "TestBothIngressesBlockWhenEveryGroupMemberIsDown",
    "TestBothIngressesFilterDNSServiceBindings",
    "TestBothIngressesKeepDomainTrafficAndDNSOnTheirRule",
    "TestBothIngressesKeepHostDirectOnItsRuleAfterFailure",
    "TestBothIngressesKeepLANOnItsRuleAfterFailure",
    "TestBothIngressesKeepStandardChainOnItsHopsAfterFailure",
    "TestBothIngressesUseIPAndDefaultWhenWebPrefaceIsUnrecognized",
    "TestGuestBytesThroughRealChain",
    "TestSwitchCancelsPendingWebPrefacesOnBothIngresses",
    "TestStandardFileReloadSwitchesDataPlaneOnBothIngresses",
    "TestTailnetExitRunsOnlyTheGuestPolicy",
)


def run_tests(*flags):
    gateway_go = Path(__file__).resolve().parents[1] / "scripts/gateway-go.sh"
    ran, skipped = set(), set()
    with subprocess.Popen(
        [str(gateway_go), "test", "-json", *flags, "./..."],
        stdout=subprocess.PIPE, text=True,
    ) as process:
        for line in process.stdout:
            event = json.loads(line)
            print(event.get("Output", ""), end="", flush=True)
            test = event.get("Test", "")
            if test and "/" not in test:
                key = (event["Package"], test)
                if event["Action"] == "run":
                    ran.add(key)
                elif event["Action"] == "skip":
                    skipped.add(key)
        returncode = process.wait()
    if returncode != 0:
        raise SystemExit(returncode)
    return ran, skipped


ordinary, skipped = run_tests()
race, _ = run_tests("-race", "-skip", "^(" + "|".join(RACE_EXCEPTIONS) + ")$")
expected = {("local.avm/gateway", name) for name in RACE_EXCEPTIONS}
ordinary_only = ordinary - race
race_only = race - ordinary
skipped_exceptions = skipped & expected
if ordinary_only != expected or race_only or skipped_exceptions:
    for label, tests in (
        ("预期只在普通轮运行", expected),
        ("实际只在普通轮运行", ordinary_only),
        ("只在竞态轮运行", race_only),
        ("普通轮跳过的竞态例外", skipped_exceptions),
    ):
        print(f"{label}：{', '.join(f'{pkg}/{test}' for pkg, test in sorted(tests))}", file=sys.stderr)
    raise SystemExit("网关测试覆盖差集不符")
print("PASS: 网关普通与竞态两轮覆盖差集")
