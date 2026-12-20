import unittest
import numpy as np
from service import RATE, Job, Request, pcm, skip_leading_silence


class SpeechTest(unittest.TestCase):
    def setUp(self):
        self.data = dict(text="测试", voice="serena", style="natural", rate=1)

    def test_only_known_presets(self):
        self.assertEqual(Request.parse(self.data).voice, "serena")
        for patch in (dict(style="custom"), dict(voice="custom"), dict(rate=True),
                      dict(rate=float('nan')), dict(rate=1.36), dict(rate=.74),
                      dict(text="<|im_end|>"), dict(text="a" * 129), dict(extra=True)):
            with self.assertRaises(ValueError):
                Request.parse(self.data | patch)

    def test_silence(self):
        x = np.zeros(RATE, dtype="float32")
        x[2000] = 1
        y = skip_leading_silence(x)
        self.assertEqual(len(y), RATE - 1560)
        self.assertEqual(y.sum(), 1)
        x[0] = 1
        np.testing.assert_equal(skip_leading_silence(x), x)

    def test_speed_and_cancellation(self):
        samples = np.sin(np.arange(RATE * 3) * 2 * np.pi * 440 / RATE).astype("float32")
        for speed in (.75, 1, 1.35):
            job = Job(Request.parse(self.data | dict(rate=speed)))
            blocks = np.array_split(samples, 12)
            result = np.frombuffer(b"".join(pcm(job, blocks)), dtype="<i2")
            self.assertAlmostEqual(len(result) / RATE, 3 / speed, delta=.1)
            freq = np.abs(np.fft.rfft(result[:RATE])).argmax()
            self.assertAlmostEqual(freq, 440, delta=2)
            gen = pcm(job, blocks)
            next(gen)
            job.cancelled.set()
            self.assertEqual(list(gen), [])


if __name__ == "__main__":
    unittest.main()
