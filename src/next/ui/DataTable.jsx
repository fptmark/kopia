import React, { use, useLayoutEffect, useMemo, useRef, useState } from "react";
import { formatCount } from "../format";
import { getCoreRowModel, getPaginationRowModel, getSortedRowModel, useReactTable } from "@tanstack/react-table";
import Button from "react-bootstrap/Button";
import { createPortal } from "react-dom";
import { PagerSlotContext } from "./PagerSlot";
import { UIPreferencesContext } from "../../contexts/UIPreferencesContext";
import { EmptyState } from "./Feedback";
import { Select } from "./Form";

const PAGE_SIZES = [10, 25, 50, 100];

function Pager({ index, pageCount, setPageIndex }) {
  return (
    <div className="pager">
      <Button
        size="sm"
        variant="secondary"
        aria-label="First page"
        disabled={index === 0}
        onClick={() => setPageIndex(0)}
      >
        {"«"}
      </Button>
      <Button
        size="sm"
        variant="secondary"
        aria-label="Previous page"
        disabled={index === 0}
        onClick={() => setPageIndex(index - 1)}
      >
        {"‹"}
      </Button>
      <span>
        Page {index + 1} of {formatCount(pageCount)}
      </span>
      <Button
        size="sm"
        variant="secondary"
        aria-label="Next page"
        disabled={index >= pageCount - 1}
        onClick={() => setPageIndex(index + 1)}
      >
        {"›"}
      </Button>
      <Button
        size="sm"
        variant="secondary"
        aria-label="Last page"
        disabled={index >= pageCount - 1}
        onClick={() => setPageIndex(pageCount - 1)}
      >
        {"»"}
      </Button>
    </div>
  );
}

/**
 * The one table of the UI: sorting by clicking a header, paging, optional row selection with a header
 * checkbox for the current page, and an empty message.
 *
 * columns: [{ id, header, accessor?, cell?, sortable?, align?: "end" | "center", width?, className?, sortFn? }]
 *   className is added to the column's header and cells (e.g. "nx-elastic": the column that takes the room the others leave)
 *   accessor(row) gives the value that is sorted and passed to cell(row, value); without it the column
 *   is not sortable. A row whose accessor gives undefined (a cell showing "—") sorts after the others
 *   in both directions. cell defaults to showing the value.
 * selection: { selected: {id: true}, onChange(selected), isSelectable?(row) }
 * initialSort: { id, desc }
 * interactive: true on a column keeps clicks in its cells from reaching the row's own onClick (buttons, links).
 * paged: false shows every row at once with no footer (a short list, or one whose order is its meaning).
 * tight: less space between the columns, for a table with many that must fit on one line (use with oneLine).
 * compact: tighter rows, for a table inside a panel. indent: set in from the left, for a table nested under a row.
 * rowProps(row): extra props for that row's <tr> (className, onClick, data-testid, ...).
 * rowDetail(row): a node shown in a full-width row under that row, or nothing.
 */
export function DataTable({
  data,
  columns,
  getRowId,
  selection,
  initialSort,
  pageSize: pageSizeProp,
  emptyText = "Nothing to show.",
  footer = true,
  label = "table",
  oneLine = false,
  tight = false,
  head = true,
  paged = true,
  compact = false,
  indent = false,
  rowProps,
  rowDetail,
  ...rest
}) {
  const prefs = use(UIPreferencesContext);
  const slot = use(PagerSlotContext)?.slot;
  const preferred = pageSizeProp ?? prefs?.pageSize ?? 25;
  const sizes = PAGE_SIZES.includes(preferred) ? PAGE_SIZES : [...PAGE_SIZES, preferred].sort((a, b) => a - b);

  const [sorting, setSorting] = useState(initialSort ? [initialSort] : []);
  const [pageIndex, setPageIndex] = useState(0);
  const [chosenPageSize, setPageSize] = useState(preferred);
  const pageSize = paged ? chosenPageSize : Math.max(1, data.length);

  const defs = useMemo(
    () =>
      columns.map((c) => ({
        id: c.id,
        header: typeof c.header === "string" ? c.header : "",
        accessorFn: c.accessor ?? (() => null),
        enableSorting: c.sortable !== false && !!c.accessor,
        sortingFn: c.sortFn ?? "auto",
        sortDescFirst: false,
        sortUndefined: "last",
        meta: c,
      })),
    [columns],
  );

  const pageCount = Math.max(1, Math.ceil(data.length / pageSize));
  const index = Math.min(pageIndex, pageCount - 1);

  const table = useReactTable({
    data,
    columns: defs,
    getRowId: getRowId ? (row) => String(getRowId(row)) : undefined,
    state: { sorting, pagination: { pageIndex: index, pageSize } },
    onSortingChange: (updater) => {
      setSorting(updater);
      setPageIndex(0);
    },
    onPaginationChange: () => {},
    autoResetPageIndex: false,
    getCoreRowModel: getCoreRowModel(),
    getSortedRowModel: getSortedRowModel(),
    getPaginationRowModel: getPaginationRowModel(),
  });

  const rows = table.getRowModel().rows;
  const total = data.length;
  const first = total === 0 ? 0 : index * pageSize + 1;
  const last = Math.min(total, (index + 1) * pageSize);

  // Column widths are measured whenever the data is (re)loaded and then held, so paging and sorting never
  // make the columns jump.
  const tableRef = useRef(null);
  const sig = columns.map((c) => c.id).join("|") + (selection ? "+" : "");
  const [measured, setMeasured] = useState(null);
  const widths =
    total > 0 && measured?.sig === sig && measured.data === data && measured.columns === columns
      ? measured.widths
      : null;
  useLayoutEffect(() => {
    // only a table that pages or sorts needs its columns held still
    if (!paged || widths || total === 0 || !tableRef.current) {
      return;
    }
    const w = [...tableRef.current.querySelectorAll("tbody tr:first-child > *")].map(
      (c) => c.getBoundingClientRect().width,
    );
    if (w.reduce((a, b) => a + b, 0) > 0) {
      setMeasured({ sig, data, columns, widths: w });
    }
  });

  const selectable = (row) => !selection?.isSelectable || selection.isSelectable(row);
  const idOf = (row) => (getRowId ? String(getRowId(row)) : undefined);
  const pageRows = rows.map((r) => r.original).filter(selectable);
  const ticked = selection ? pageRows.filter((r) => selection.selected[idOf(r)]).length : 0;

  const togglePage = () => {
    const next = { ...selection.selected };
    for (const r of pageRows) {
      if (ticked < pageRows.length) {
        next[idOf(r)] = true;
      } else {
        delete next[idOf(r)];
      }
    }
    selection.onChange(next);
  };

  const toggleRow = (row) => {
    const next = { ...selection.selected };
    if (next[idOf(row)]) {
      delete next[idOf(row)];
    } else {
      next[idOf(row)] = true;
    }
    selection.onChange(next);
  };

  return (
    <div className="nx-table-wrap" {...rest}>
      {pageCount > 1 && total > 0 && !slot && (
        <div className="nx-table-top">
          <Pager index={index} pageCount={pageCount} setPageIndex={setPageIndex} />
        </div>
      )}
      {pageCount > 1 &&
        total > 0 &&
        slot &&
        createPortal(<Pager index={index} pageCount={pageCount} setPageIndex={setPageIndex} />, slot)}
      <div className="nx-table-scroll">
        <table
          ref={tableRef}
          className={
            "table table-hover nx-table" +
            (compact ? " nx-table-compact" : "") +
            (indent ? " nx-table-indent" : "") +
            (oneLine ? " nx-one-line" : "") +
            (tight ? " nx-table-tight" : "") +
            (widths ? " fixed" : "")
          }
          aria-label={label}
        >
          {widths && (
            <colgroup>
              {widths.map((w, i) => (
                <col key={i} style={{ width: w }} />
              ))}
            </colgroup>
          )}
          <thead hidden={!head}>
            <tr>
              {selection && (
                <th className="check">
                  <input
                    type="checkbox"
                    className="form-check-input"
                    aria-label="Select all on this page"
                    title="Select or clear every row on this page"
                    disabled={pageRows.length === 0}
                    checked={pageRows.length > 0 && ticked === pageRows.length}
                    ref={(el) => {
                      if (el) {
                        el.indeterminate = ticked > 0 && ticked < pageRows.length;
                      }
                    }}
                    onChange={togglePage}
                  />
                </th>
              )}
              {table.getHeaderGroups()[0].headers.map((h) => {
                const c = h.column.columnDef.meta;
                const sorted = h.column.getIsSorted();
                const canSort = h.column.getCanSort();
                return (
                  <th
                    key={h.id}
                    className={[canSort && "sortable", c.align, c.className].filter(Boolean).join(" ")}
                    style={c.width ? { width: c.width } : undefined}
                    aria-sort={sorted === "asc" ? "ascending" : sorted === "desc" ? "descending" : undefined}
                    onClick={canSort ? h.column.getToggleSortingHandler() : undefined}
                  >
                    {typeof c.header === "function" ? c.header() : c.header}
                    {canSort && (
                      <span className="nx-sort">{sorted === "asc" ? "▲" : sorted === "desc" ? "▼" : ""}</span>
                    )}
                  </th>
                );
              })}
            </tr>
          </thead>
          <tbody>
            {rows.map((row) => {
              const isTicked = selection && selection.selected[idOf(row.original)];
              const { className: extraClass, ...extra } = rowProps?.(row.original) ?? {};
              const detail = rowDetail?.(row.original);
              return (
                <React.Fragment key={row.id}>
                  <tr
                    {...extra}
                    className={[isTicked && "selected", extraClass].filter(Boolean).join(" ") || undefined}
                  >
                    {selection && (
                      <td className="check">
                        {selectable(row.original) && (
                          <input
                            type="checkbox"
                            className="form-check-input"
                            aria-label={"Select row " + row.id}
                            checked={!!isTicked}
                            onChange={() => toggleRow(row.original)}
                          />
                        )}
                      </td>
                    )}
                    {row.getVisibleCells().map((cell) => {
                      const c = cell.column.columnDef.meta;
                      const value = cell.getValue();
                      return (
                        <td
                          key={cell.id}
                          className={[c.align, c.className].filter(Boolean).join(" ") || undefined}
                          onClick={c.interactive ? (e) => e.stopPropagation() : undefined}
                        >
                          {c.cell ? c.cell(row.original, value) : (value ?? "")}
                        </td>
                      );
                    })}
                  </tr>
                  {detail && (
                    <tr className="nx-expand-row">
                      <td colSpan={columns.length + (selection ? 1 : 0)}>{detail}</td>
                    </tr>
                  )}
                </React.Fragment>
              );
            })}
          </tbody>
        </table>
      </div>
      {total === 0 && <EmptyState>{emptyText}</EmptyState>}
      {footer && paged && total > 0 && (
        <div className="nx-table-foot">
          <span data-testid="range">
            {first}
            {"–"}
            {last} of {formatCount(total)}
          </span>
          <label className="nx-row">
            Rows per page
            <Select
              size="sm"
              aria-label="Rows per page"
              value={pageSize}
              onChange={(v) => {
                setPageSize(Number(v));
                setPageIndex(0);
              }}
            >
              {sizes.map((s) => (
                <option key={s} value={s}>
                  {s}
                </option>
              ))}
            </Select>
          </label>
          {pageCount > 1 && <Pager index={index} pageCount={pageCount} setPageIndex={setPageIndex} />}
        </div>
      )}
    </div>
  );
}
