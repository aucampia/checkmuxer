"""Each integration method from a Python program: python3 checks.py runs
them all, carrying on after a failure, python3 checks.py NAME... only those."""

import subprocess
import sys

STEPS = [["prepare"], ["build"]]


def style() -> int:
    return subprocess.run(["checkmuxer", "run", "--name", "style", "--", "lint"]).returncode


def tee() -> int:
    name = "tee"
    subprocess.run(["checkmuxer", "begin", name], check=True)
    proc = subprocess.Popen(["checkmuxer", "tee", name], stdin=subprocess.PIPE)
    exit_code = 0
    try:
        for step in STEPS:
            exit_code = subprocess.run(step, stdout=proc.stdin, stderr=subprocess.STDOUT).returncode
            if exit_code != 0:
                break
    except KeyboardInterrupt:
        exit_code = 130
        raise
    finally:
        proc.stdin.close()
        proc.wait()
        subprocess.run(["checkmuxer", "end", name, str(exit_code)], check=True)
    return exit_code


def fifo_path(name: str, stream: str) -> str:
    return subprocess.run(["checkmuxer", "fifo", name, stream], check=True, capture_output=True, text=True).stdout.strip()


def fifo() -> int:
    name = "fifo"
    subprocess.run(["checkmuxer", "begin", "--fifo", name], check=True)
    exit_code = 0
    try:
        with open(fifo_path(name, "stdout"), "a") as stdout, open(fifo_path(name, "stderr"), "a") as stderr:
            for step in STEPS:
                exit_code = subprocess.run(step, stdout=stdout, stderr=stderr).returncode
                if exit_code != 0:
                    break
    except KeyboardInterrupt:
        exit_code = 130
        raise
    finally:
        subprocess.run(["checkmuxer", "end", name, str(exit_code)], check=True)
    return exit_code


def eval_() -> int:
    script = 'eval "$(checkmuxer begin --fifo --eval eval)"\n'
    script += "".join(" ".join(step) + "\n" for step in STEPS)
    # Outside Linux, sh can be a bash older than checkmuxer supports.
    shell = "sh" if sys.platform == "linux" else "bash"
    return subprocess.run([shell, "-eu", "-c", script]).returncode


CHECKS = {"style": style, "tee": tee, "fifo": fifo, "eval": eval_}


def main() -> int:
    status = 0
    for name in sys.argv[1:] or CHECKS:
        status |= CHECKS[name]() != 0
    return status


if __name__ == "__main__":
    sys.exit(main())
