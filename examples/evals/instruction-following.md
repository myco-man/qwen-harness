---
{
  "description": "guards tight output-shape instructions. It tests shape, not knowledge: the assertions are a word cap and the presence of a digit",
  "profile": "default",
  "runs": 5,
  "assert": { "max_words": 4, "regex": ["[0-9]"] }
}
---

How many bits are in a kibibyte? Answer with only the number.
