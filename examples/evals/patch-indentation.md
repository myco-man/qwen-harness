---
{
  "description": "guards that an explicit column-0 instruction keeps working. The indentation defect was observed twice with only \"match the file conventions\" in the prompt; stating the column rule outright fixes it, measured 5/5. This case protects that instruction, it does not have headroom",
  "verb": "implement",
  "runs": 5,
  "assert": {
    "not_regex": ["\"code\"\\s*:\\s*\"\\s", "\\\\n\\s+export "],
    "json_schema": {
      "type": "object",
      "required": ["file", "code"],
      "properties": {
        "file": { "type": "string" },
        "code": { "type": "string", "minLength": 1 }
      }
    }
  }
}
---

Add an exported function `isUnconscious(character: Character): boolean` returning true when hp.current is 0. Every declaration in this file starts at column 0 with no leading indentation; match that exactly. @src/rules/conditions.ts
