import { signal, View } from "nsh";
import type { LogEntry } from "../api/types";
import { requestLogs } from "../store";
import { Badge, type BadgeTone } from "../ui/Badge";
import { Card } from "../ui/Card";
import { Empty } from "../ui/Empty";
import { Select, type SelectOption } from "../ui/Select";
import { Table, TableBody, TableHeadRow, Td, Th, Tr } from "../ui/Table";
import { Text } from "../ui/Text";
import { formatLocalTime, formatMs, formatZhe } from "../utils/format";

const ALL = "";
const STATUS_OK = 200;
const STATUS_SERVER_ERROR = 500;

const COLUMNS = {
  time: "w-20",
  group: "w-40",
  outcome: "w-60",
  model: "min-w-56 flex-1",
  provider: "w-48",
  discount: "w-20",
  hop: "w-20",
  ttft: "w-20",
  duration: "w-20",
  tokens: "w-32",
};

function outcomeTone(log: LogEntry): BadgeTone {
  if (log.status_code === STATUS_OK && log.outcome === "success") return "success";
  return log.status_code >= STATUS_SERVER_ERROR ? "danger" : "warning";
}

const distinct = (values: string[]) => [...new Set(values.filter(Boolean))].sort();

export function LogsPanel() {
  const groupFilter = signal(ALL);
  const outcomeFilter = signal(ALL);

  const groupOptions = (): SelectOption[] => [
    { value: ALL, title: "全部路由组" },
    ...distinct(requestLogs().map((log) => log.group_alias)).map((alias) => ({ value: alias, title: alias })),
  ];
  const outcomeOptions = (): SelectOption[] => [
    { value: ALL, title: "全部结果" },
    ...distinct(requestLogs().map((log) => log.outcome)).map((outcome) => ({ value: outcome, title: outcome })),
  ];
  const filtered = () =>
    requestLogs().filter(
      (log) =>
        (groupFilter() === ALL || log.group_alias === groupFilter()) &&
        (outcomeFilter() === ALL || log.outcome === outcomeFilter()),
    );

  return (
    <Card
      testID="logs"
      header={
        <>
          <Text variant="section" heading>
            请求流水
          </Text>
          <Text variant="caption" testID="logs-count">
            {filtered().length} / {requestLogs().length} 条，保留最近 200 条
          </Text>
          <View class="flex-1" />
          <Select
            label="按路由组筛选"
            labelHidden
            class="w-48"
            options={groupOptions()}
            value={groupFilter()}
            onChange={groupFilter.set}
          />
          <Select
            label="按结果筛选"
            labelHidden
            class="w-56"
            options={outcomeOptions()}
            value={outcomeFilter()}
            onChange={outcomeFilter.set}
          />
        </>
      }
    >
      <If
        when={filtered().length > 0}
        else={
          <Empty
            title={requestLogs().length === 0 ? "还没有请求" : "没有符合筛选条件的请求"}
            hint={requestLogs().length === 0 ? "代理入口收到的请求会出现在这里。" : "换一个路由组或结果。"}
          />
        }
      >
        <Table label="请求流水" width="wide">
          <TableHeadRow>
            <Th class={COLUMNS.time} label="时间" />
            <Th class={COLUMNS.group} label="路由组" />
            <Th class={COLUMNS.outcome} label="结果" />
            <Th class={COLUMNS.model} label="命中模型" />
            <Th class={COLUMNS.provider} label="供应商 / 精度" />
            <Th class={COLUMNS.discount} label="成交折数" end />
            <Th class={COLUMNS.hop} label="升舱" />
            <Th class={COLUMNS.ttft} label="首包" end />
            <Th class={COLUMNS.duration} label="总耗时" end />
            <Th class={COLUMNS.tokens} label="Tokens 入 / 出" end />
          </TableHeadRow>
          <TableBody>
            <Each of={filtered()} key={(log) => log.request_id}>
              {(log) => (
                <Tr>
                  <Td class={COLUMNS.time}>
                    <Text variant="numMuted">{formatLocalTime(log().time)}</Text>
                  </Td>
                  <Td class={COLUMNS.group}>
                    <Text variant="code">{log().group_alias}</Text>
                  </Td>
                  <Td class={COLUMNS.outcome}>
                    <Badge label={`${log().status_code} ${log().outcome}`} tone={outcomeTone(log())} />
                    <If when={log().error}>
                      <Text variant="caption">{log().error}</Text>
                    </If>
                  </Td>
                  <Td class={COLUMNS.model}>
                    <Text variant="code" selectable>
                      {log().model_id || "—"}
                    </Text>
                  </Td>
                  <Td class={COLUMNS.provider}>
                    <View class="flex-row items-center gap-2">
                      <Text variant="codeMuted">{log().provider_tag || "—"}</Text>
                      <If when={log().quantization}>
                        <Badge label={log().quantization} />
                      </If>
                    </View>
                  </Td>
                  <Td class={COLUMNS.discount} end>
                    <Text variant="num">{log().discount_ratio > 0 ? formatZhe(log().discount_ratio) : "—"}</Text>
                  </Td>
                  <Td class={COLUMNS.hop}>
                    <If when={log().attempts > 0} else={<Text variant="numMuted">—</Text>}>
                      <Badge label={`Hop ${log().hop}`} tone={log().hop > 0 ? "primary" : "neutral"} />
                    </If>
                  </Td>
                  <Td class={COLUMNS.ttft} end>
                    <Text variant="num">{log().ttft_ms > 0 ? formatMs(log().ttft_ms) : "—"}</Text>
                  </Td>
                  <Td class={COLUMNS.duration} end>
                    <Text variant="num">{formatMs(log().duration_ms)}</Text>
                  </Td>
                  <Td class={COLUMNS.tokens} end>
                    <Text variant="num">
                      {log().prompt_tokens} / {log().completion_tokens}
                    </Text>
                  </Td>
                </Tr>
              )}
            </Each>
          </TableBody>
        </Table>
      </If>
    </Card>
  );
}
