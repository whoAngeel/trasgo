"""Print the resolved compute device as JSON: python -m worker_runtime."""

import json
import sys

from worker_runtime.device import DeviceUnavailableError, resolve_device


def main() -> int:
    try:
        device = resolve_device()
    except (DeviceUnavailableError, ValueError) as exc:
        print(json.dumps({"error": str(exc)}), file=sys.stderr)
        return 1

    import torch

    info = {"device": device, "torch": torch.__version__}
    if device == "cuda":
        info["name"] = torch.cuda.get_device_name(0)
    print(json.dumps(info))
    return 0


if __name__ == "__main__":
    sys.exit(main())
