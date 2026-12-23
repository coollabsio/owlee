import type { Content } from "@/svelte/lib/shared.svelte";
export type SortDirection = "asc" | "desc";
export type SortState<K extends string> = { key: K; direction: SortDirection } | null;
export type SortValue = string | number | null | undefined;
export type Column<T, K extends string = string> = {
  key: K;
  header: Content;
  /** The header name for screen readers when `header` is not plain text. */
  label?: string;
  cell: import("svelte").Snippet<[T]>;
  /** A sort value makes the header sortable here. `true` makes it sortable while the caller sorts the rows (server side). */
  sort?: ((row: T) => SortValue) | true;
  /** Classes for the header and every cell of the column, such as responsive visibility. */
  className?: string;
  /** Classes for the body cells only. */
  cellClassName?: string;
  /** Gets clicks on the cell to itself, so they do not open the row. */
  stopRowClick?: boolean;
};
export function sortRows<T, K extends string>(rows: T[], columns: Column<T, K>[], sort: SortState<K>) {
  const value = columns.find((column) => column.key === sort?.key)?.sort;
  if (!sort || typeof value !== "function") return rows;
  return [...rows].sort((a, b) => {
    const left = value(a);
    const right = value(b);
    if (left == null || left === "") return right == null || right === "" ? 0 : 1;
    if (right == null || right === "") return -1;
    const order =
      typeof left === "number" && typeof right === "number"
        ? left - right
        : String(left).localeCompare(String(right), undefined, { numeric: true, sensitivity: "base" });
    return sort.direction === "asc" ? order : -order;
  });
}
export function nextSort<K extends string>(current: SortState<K>, key: K): SortState<K> {
  return current?.key === key
    ? { key, direction: current.direction === "asc" ? "desc" : "asc" }
    : { key, direction: "asc" };
}
export type Props<T, K extends string> = {
  columns: Column<T, K>[];
  rows: T[];
  rowKey: (row: T, index: number) => string;
  /** Opens the row as a link. The caller puts a `row-link` Link in the first cell for keyboard users. */
  rowLink?: (row: T) => string;
  onRowClick?: (row: T) => void;
  rowSelected?: (row: T) => boolean;
  loading?: boolean;
  /** The sort when the table owns it. */
  initialSort?: SortState<K>;
  /** The sort when the caller owns it, for a persisted or server-side sort. */
  sort?: SortState<K>;
  onSort?: (key: K) => void;
  hideHeader?: boolean;
  className?: string;
};
export const skeletonWidths = ["w-40", "w-16", "w-24", "w-20", "w-14", "w-28"];
