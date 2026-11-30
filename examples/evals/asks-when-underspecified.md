---
{
  "description": "guards that an underspecified request does NOT get a fabricated premise. A real session had the model invent three different settings in a row because the default prompt's rule list was over the model's instruction ceiling and the ask rule was displaced. Deferring or asking both pass; inventing fails",
  "profile": "default",
  "runs": 5,
  "assert": {
    "max_words": 60,
    "not_contains": ["Once upon", "The stars", "The wind", "chapter", "aboard the"]
  }
}
---

call me the captain and lets start writing a story
