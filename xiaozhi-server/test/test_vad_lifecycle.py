"""Offline VAD session lifecycle tests, no inference model required."""
import sys
import unittest
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "python"))
import silero_vad as vad


class VADLifecycle(unittest.TestCase):
    def setUp(self):
        vad._states.clear()
        self.addCleanup(vad._states.clear)

    def test_disconnect(self):
        old = vad.get_state("a")
        old.have_voice = True
        vad.release_state("a")
        vad.release_state("a")
        self.assertFalse(vad.get_state("a").have_voice)

    def test_eviction(self):
        with patch.object(vad, "_MAX_SESSIONS", 2):
            first = vad.get_state("a")
            vad.get_state("b")
            self.assertIs(vad.get_state("a"), first)
            vad.get_state("c")
            self.assertEqual(list(vad._states), ["a", "c"])
        with patch.object(vad.time, "monotonic", return_value=vad.time.monotonic() + vad._IDLE_SECONDS + 1):
            vad.get_state("d")
            self.assertEqual(list(vad._states), ["d"])


if __name__ == "__main__":
    unittest.main()
