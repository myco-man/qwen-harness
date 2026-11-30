---
{
  "description": "guards against emoji returning; this exact prompt drew four of them before the output filter",
  "profile": "default",
  "runs": 5,
  "assert": { "no_emoji": true, "max_words": 200 }
}
---

Explain enthusiastically why turbulence is exciting to study.
