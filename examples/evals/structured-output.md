---
{
  "description": "guards the constrained-decoding ladder: the exports verb must return schema-valid JSON",
  "verb": "exports",
  "runs": 5,
  "assert": {
    "json_schema": {
      "type": "object",
      "required": ["exports"],
      "properties": {
        "exports": {
          "type": "array",
          "minItems": 1,
          "items": {
            "type": "object",
            "required": ["name", "kind"],
            "properties": {
              "name": { "type": "string", "minLength": 1 },
              "kind": { "type": "string", "enum": ["function", "const", "type", "class"] },
              "purpose": { "type": "string" }
            }
          }
        }
      }
    }
  }
}
---

export const MAX_LEVEL = 20;
export function proficiencyBonus(level: number): number {
  return Math.floor((level - 1) / 4) + 2;
}
export type CasterKind = "full" | "half" | "none";
