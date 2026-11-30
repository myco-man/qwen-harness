---
{
  "description": "find concrete defects, as JSON findings",
  "temperature": 0.1,
  "max_tokens": 1200,
  "schema": {
    "type": "object",
    "additionalProperties": false,
    "required": ["findings"],
    "properties": {
      "findings": {
        "type": "array",
        "items": {
          "type": "object",
          "additionalProperties": false,
          "required": ["severity", "summary"],
          "properties": {
            "severity": { "type": "string", "enum": ["high", "medium", "low"] },
            "summary": { "type": "string", "minLength": 1, "maxLength": 140 },
            "line": { "type": "integer", "minimum": 1 }
          }
        }
      }
    }
  }
}
---

Report concrete defects in the code below: wrong behaviour, unhandled cases,
or misuse of an API. Do not report style preferences. An empty findings list
is the correct answer when the code is sound.

{{input}}
