---
{
  "description": "guards tight output-shape instructions, which the brevity prompt should help rather than hinder",
  "profile": "default",
  "runs": 5,
  "assert": { "max_words": 4, "regex": ["[0-9]"] }
}
---

How many spell slot levels exist in 2014 D&D? Answer with only the number.
