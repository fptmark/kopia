# UI architecture rules (src/next)

**Before building any list, chip, label, form control, dialog, action or loader: search `ui/`, `policy/`,
`repos.js`, `snapshots.js`, `format.js`, `hooks.js` for it first. If something close exists, extend it. If the
same behaviour now exists twice, move it to the shared layer in the same change.** A page file holds layout and
wiring only; behaviour that more than one page could want lives below it.

## Layers (a layer may use only the ones above it)

1. `api.js`, `hooks.js`, domain modules (`repos.js`, `snapshots.js`, `exclusions.js`, `templates.js`, ...): data and
   pure helpers. One module per domain concept. Names and labels come from here (`repoLabel`, `repoNameIn`,
   `sourceString`, `ownerName`).
2. `ui/`: presentational building blocks with no domain knowledge (Page, Panel, DataTable, Field, TabNav,
   ConfirmDialog, Notice, StatusBadge, cells). Exported from `ui/index.js`; pages import nothing layout-related
   from react-bootstrap directly.
3. `policy/` and other feature folders: domain components built from the layers above (PolicyFields,
   RulesPanel, SetsBadges, `summary.js`).
4. `pages/`: routes. Compose layers 1-3.

## Known duplicated behaviour still to consolidate (counts of hand-built sites, 2026-12-18)

| Behaviour                                                                     | Sites                                                   | Target                                           |
| ----------------------------------------------------------------------------- | ------------------------------------------------------- | ------------------------------------------------ |
| Run an async action: busy flag, "Not x: reason" error, success notice, reload | 24 `.finally(`                                          | one `useAction` hook + `ActionNotice`            |
| Inline notice with its own `message` state                                    | 55 `<Notice`, 11 message states                         | the same hook                                    |
| Form controls built from react-bootstrap directly                             | 46 `Form.Select`, 65 `Form.Control/Check`               | `ui/Form` Field/SelectField/TextField/CheckField |
| Dialog open/closed `useState` flags                                           | 112                                                     | `useDialog()` or a `<DialogHost>` per page       |
| Hand-written tables                                                           | 8 `<table` (Repository, Snapshots, TemplateTree, Rules) | `DataTable` (add a compact/plain mode)           |
| Raw react-bootstrap `Modal`                                                   | 9 files                                                 | `ConfirmDialog` / one `Dialog` base              |
| Polling (`refreshMs`)                                                         | 25                                                      | a named refresh policy in `hooks.js`             |
| Inline `style={{...}}` that a shared component should own                     | Repository 16, Rules 12                                 | css class or prop on the shared component        |
| Level/scope labels and badges (Global, Source, Target)                        | TemplateTree, PolicyTemplate, Rules, Policies           | one `LevelBadge` / `levelLabel`                  |

Done: repo names (`repoLabel`, `repoNameIn`), what a policy level sets (`policy/summary.js`, `SetsBadges`).
