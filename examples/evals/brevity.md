---
{
  "description": "guards the brevity system prompt: a factual question must not draw a padded essay",
  "profile": "default",
  "runs": 5,
  "assert": {
    "max_words": 140,
    "not_contains": ["Great question", "In summary", "journey", "Hope that helps"],
    "no_emoji": true
  }
}
---

What does the Reynolds number represent physically?
