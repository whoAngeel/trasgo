"""Print the resolved device and backend as JSON: python -m worker_runtime."""

import json
import sys
from dataclasses import asdict

from worker_runtime.device import DeviceUnavailableError, backend_info, resolve_device


def main() -> int:
    try:
        info = backend_info(resolve_device())
    except (DeviceUnavailableError, ValueError, RuntimeError) as exc:
        print(json.dumps({"error": str(exc)}), file=sys.stderr)
        return 1

    import torch

    print(json.dumps({"torch": torch.__version__, **asdict(info)}))
    return 0


if __name__ == "__main__":
    sys.exit(main())
