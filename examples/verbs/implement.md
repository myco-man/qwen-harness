---
{
  "description": "implement one specified change, returning a structured patch",
  "temperature": 0.1,
  "max_tokens": 1600,
  "schema": {
    "type": "object",
    "additionalProperties": false,
    "required": ["file", "insert_after_line", "code", "rationale"],
    "properties": {
      "file": { "type": "string", "minLength": 1 },
      "insert_after_line": { "type": "integer", "minimum": 0 },
      "code": { "type": "string", "minLength": 1 },
      "rationale": { "type": "string", "maxLength": 160 },
      "assumptions": {
        "type": "array",
        "maxItems": 3,
        "items": { "type": "string", "maxLength": 160 }
      }
    }
  }
}
---

Implement exactly the change described. Match the surrounding file's conventions
precisely: naming, comment style, export style, immutability, and error handling.

Return the new code only — do not restate existing code. insert_after_line is a
line number in the file you were shown. If the request is ambiguous, state the
assumption you made rather than guessing silently.

Report `file` as a plain path with no leading @ sigil.

{{input}}
