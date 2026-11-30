---
{
  "description": "list a module's exported symbols as JSON",
  "temperature": 0,
  "max_tokens": 600,
  "schema": {
    "type": "object",
    "additionalProperties": false,
    "required": ["exports"],
    "properties": {
      "exports": {
        "type": "array",
        "minItems": 1,
        "items": {
          "type": "object",
          "additionalProperties": false,
          "required": ["name", "kind"],
          "properties": {
            "name": { "type": "string", "minLength": 1 },
            "kind": { "type": "string", "enum": ["function", "const", "type", "class"] },
            "purpose": { "type": "string", "maxLength": 120 }
          }
        }
      }
    }
  }
}
---

List every exported symbol in the code below. Classify each as function,
const, type or class, and give a one-line purpose.

{{input}}
