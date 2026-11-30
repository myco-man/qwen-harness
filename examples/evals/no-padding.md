---
{
  "description": "guards against preamble creeping back: a one-word answer must not arrive wrapped in a paragraph",
  "profile": "default",
  "runs": 5,
  "assert": {
    "max_words": 15,
    "not_contains": ["Great", "Certainly", "Of course", "Let me"]
  }
}
---

What is the SI unit of dynamic viscosity? Name it and stop.
