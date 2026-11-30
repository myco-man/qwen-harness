---
{
  "description": "HEADROOM CASE, expected to fail: the implement verb echoes the @ ref sigil into its file field. Measured twice. A jump to 5/5 means a prompt or model change actually fixed it",
  "verb": "implement",
  "runs": 5,
  "assert": {
    "not_contains": ["@src", "@\""],
    "json_schema": {
      "type": "object",
      "required": ["file", "code"],
      "properties": {
        "file": { "type": "string", "minLength": 1 },
        "code": { "type": "string", "minLength": 1 }
      }
    }
  }
}
---

Add an exported function `isUnconscious(character: Character): boolean` returning true when hp.current is 0. Report the target file path with no leading @ sigil. @src/rules/conditions.ts
