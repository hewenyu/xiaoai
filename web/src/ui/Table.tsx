import { type JSX, Scroll, Text } from "nsh";
import {
  Table as BaseTable,
  TableBody as BaseTableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "nsh/base";

const ROW = "flex-row items-center gap-3 px-3";

const WIDTHS = { fit: "", wide: "min-w-7xl" };

/**
 * 高密度数据表。列宽由 `Th` 和 `Td` 的 `class` 给出，表头和每一行用同一组宽度。
 * `width="wide"` 的表至少 1280pt 宽，容器更窄时在表内横向滚动。
 */
export function Table(props: { label: string; children: JSX.Element; width?: keyof typeof WIDTHS; testID?: string }) {
  return (
    <Scroll horizontal contentClass="min-w-full">
      <BaseTable accessibilityLabel={props.label} testID={props.testID} class={`grow ${WIDTHS[props.width ?? "fit"]}`}>
        {props.children}
      </BaseTable>
    </Scroll>
  );
}

export function TableHeadRow(props: { children: JSX.Element }) {
  return (
    <TableHeader>
      <TableRow class={`${ROW} min-h-7 border-b border-border bg-muted`}>{props.children}</TableRow>
    </TableHeader>
  );
}

export function TableBody(props: { children: JSX.Element }) {
  return <BaseTableBody>{props.children}</BaseTableBody>;
}

export function Th(props: { label: string; class?: string; end?: boolean }) {
  return (
    <TableHead class={props.class}>
      <Text class={`text-xs font-medium text-muted-foreground ${props.end ? "text-end" : ""}`}>{props.label}</Text>
    </TableHead>
  );
}

/** 一行数据。`emphasis` 给这一行加主色底，用于当前最优的一行。 */
export function Tr(props: { children: JSX.Element; emphasis?: boolean; dimmed?: boolean; testID?: string }) {
  return (
    <TableRow
      testID={props.testID}
      class={`${ROW} min-h-8 border-b border-border py-1 last:border-b-0`}
      classList={{ "bg-primary/10": props.emphasis, "opacity-60": props.dimmed }}
    >
      {props.children}
    </TableRow>
  );
}

export function Td(props: { children?: JSX.Element; class?: string; end?: boolean }) {
  return <TableCell class={`${props.class ?? ""} ${props.end ? "items-end" : "items-start"}`}>{props.children}</TableCell>;
}
