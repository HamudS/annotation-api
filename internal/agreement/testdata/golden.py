"""Rebuild golden.json: labels, and the report that labelcheck gives for them.

    pip install git+https://github.com/HamudS/labelcheck
    python3 internal/agreement/testdata/golden.py

The labels are made up. The Go tests check that this service reports the same.
"""

import csv
import json
import random
from pathlib import Path

from labelcheck import analyze

HERE = Path(__file__).parent


def example():
    data = {}
    with open(HERE / "../../../examples/sentiment.csv", encoding="utf-8") as handle:
        for row in csv.DictReader(handle):
            data.setdefault(row["item"], {})[row["annotator"]] = row["label"]
    return data


def made_up(rng, labels, people, items):
    """Labels with gaps, where people mostly agree with a hidden right answer."""
    data = {}
    for number in range(items):
        truth = rng.choice(labels)
        for person in rng.sample(people, rng.randint(1, len(people))):
            label = truth if rng.random() < 0.7 else rng.choice(labels)
            data.setdefault(f"item-{number:03}", {})[person] = label
    return data


rng = random.Random(2026)
people = ["amina", "ben", "dawit", "sara", "أحمد"]
cases = [
    ("example file", "nominal", 0.67, example()),
    ("categories with gaps", "nominal", 0.5, made_up(rng, list("abcde"), people, 80)),
    ("ratings", "ordinal", 0.67, made_up(rng, ["1", "2", "3", "4", "5"], people, 80)),
    ("same number, other text", "ordinal", 0.9, made_up(rng, ["1", "1.0", "2", "2.50"], people, 40)),
    ("measurements", "interval", 0.67, made_up(rng, ["-3.5", "0", "1e2", "7.25"], people, 60)),
    ("one label only", "nominal", 0.67, {"1": {"ben": "x", "sara": "x"}, "2": {"ben": "x"}}),
]
golden = [
    {
        "name": name,
        "labels": [[i, person, x] for i, labels in data.items() for person, x in labels.items()],
        "report": analyze(data, level, threshold).to_dict(),
    }
    for name, level, threshold, data in cases
]
(HERE / "golden.json").write_text(json.dumps(golden, ensure_ascii=False) + "\n", encoding="utf-8")
