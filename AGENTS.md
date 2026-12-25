# gdl Repository Rules & Conventions

## Web UI (`ui/`) — Strict HeroUI Rule
- **NEVER use native HTML form or interactive elements** (`<input>`, `<select>`, `<textarea>`, `<button>`, `<label>`, checkboxes, radios, toggles) in `ui/src/`.
- **ALWAYS use HeroUI v3 (`@heroui/react`) components**:
  - Buttons / toggles: `Button`, `ToggleButton`
  - Text inputs & areas: `Input`, `TextArea`, `TextField`, `SearchField`, `NumberField`
  - Dropdowns: `Select` (`Select.Trigger`, `Select.Value`, `Select.Indicator`, `Select.Popover`) + `ListBox` (`ListBox.Item`, `ListBox.ItemIndicator`)
  - Booleans: `Checkbox` (`Checkbox.Control`, `Checkbox.Indicator`, `Checkbox.Content`) or `Switch` (`Switch.Content`, `Switch.Control`, `Switch.Thumb`)
  - Labels & navigation: `Label`, `Tabs`, `Chip`, `Modal`, `Disclosure`, `Tooltip`
- **Sole exception**: An invisible `<input type="file" className="hidden" />` used strictly as a programmatic file-picker trigger behind a HeroUI `<Button>`.

## Go Backend Conventions
- Build with `CGO_ENABLED=0` and `-tags sqlite`.
- Primary JSON-RPC 2.0 namespace is `gdl.*`; keep `aria2.*` aliases strictly for aria2c-compatible methods.
- Do not add `ffmpeg` runtime dependencies; media JS challenges prefer `bun` → `node` → `deno` on PATH and fall back to managed QuickJS-NG (`qjs`).
