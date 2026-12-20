"""Runs the tests with the dependencies installed in ./deps-test, and writes reports/junit.xml."""
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path[:0] = [str(HERE / "deps-test"), str(HERE)]

import pytest  # noqa: E402

(HERE / "reports").mkdir(exist_ok=True)
sys.exit(pytest.main(["-q", "-p", "no:cacheprovider", "--junitxml", str(HERE / "reports" / "junit.xml"), str(HERE / "tests")]))
