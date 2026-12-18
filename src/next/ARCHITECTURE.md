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

## Shared pieces (use these; do not rebuild them)

| Need                                                  | Use                                                                                  |
| ----------------------------------------------------- | ------------------------------------------------------------------------------------ |
| Name of a target / how to label it                    | `repoLabel`, `repoNameIn`, `useRepoNames` (`repos.js`)                               |
| What a level (global/source/target) sets              | `policy/summary.js` + `<SetsBadges>`                                                 |
| Run an async action: busy, "Not x: why", success note | `useNotice` + `useAction` (`hooks.js`), shown with `<NoticeBar>` / `<NoticeText>`    |
| Poll something that changes on its own                | `useLoad(..., { refreshMs: POLL.live \| ..., until })` (`hooks.js`)                  |
| Any table                                             | `<DataTable>` (`paged`, `compact`, `indent`, `rowProps`, `rowDetail`, `interactive`) |
| Text box, drop-down, checkbox                         | `<TextInput>`, `<Select options>`, `<Check>` (value in, value out; `ui/Form.jsx`)    |
| Labelled field, switch, number                        | `<Field>`, `<SwitchField>`, `<NumberField>`                                          |
| Any modal                                             | `<Dialog title footer onClose>`; yes/no is `<ConfirmDialog>`                         |
| Ignore-errors rule options                            | `<IgnoreFields>`, `<ErrorKindSelect>`, `<IgnoreForSelect>`                           |
| Status label, pill for a source/target                | `<StatusBadge>`, `<Chip>`                                                            |
| "Nothing here" text, inline spinner                   | `<Muted>`, `<Busy>`                                                                  |

react-bootstrap `Form`, `Modal` and `Spinner` are used only inside `ui/`.

## Known gaps

- `pages/Repository.jsx` builds its target list from `<tr>` components that each own their loaders, so it is still
  a hand-written table; `DataTable` cannot host per-row hooks.
- Dialog open/closed `useState` flags (about 110) are the plain React pattern and stay as they are.
