import { View } from "nsh";
import type { Pool, PoolEntry } from "../api/types";
import { blockProvider, clearCooldown, remainingNow } from "../store";
import { Badge } from "../ui/Badge";
import { Banner } from "../ui/Banner";
import { Button } from "../ui/Button";
import { Card } from "../ui/Card";
import { Disclosure } from "../ui/Disclosure";
import { Empty } from "../ui/Empty";
import { Table, TableBody, TableHeadRow, Td, Th, Tr } from "../ui/Table";
import { Text } from "../ui/Text";
import { formatDuration, formatMs, formatRatio, formatTps, formatUsd, formatZhe } from "../utils/format";

const TOP_RANK = 1;

const COLUMNS = {
  rank: "w-8",
  discount: "w-40",
  model: "min-w-56 flex-1",
  provider: "w-44",
  price: "w-40",
  closing: "w-16",
  latency: "w-20",
  throughput: "w-24",
  status: "w-36",
  actions: "w-44",
};

const REJECTED_COLUMNS = {
  model: "min-w-56 flex-1",
  provider: "w-44",
  quantization: "w-20",
  reason: "w-52",
  detail: "min-w-64 flex-1",
};

function EntryRow(props: { groupId: number; entry: PoolEntry }) {
  const top = () => props.entry.rank === TOP_RANK;
  const closing = () =>
    props.entry.closing_in_sec === null ? "常驻" : formatDuration(remainingNow(props.entry.closing_in_sec));
  return (
    <Tr emphasis={top()} dimmed={props.entry.cooling_down} testID={`entry-${props.groupId}-${props.entry.key}`}>
      <Td class={COLUMNS.rank}>
        <Text variant={top() ? "numAccent" : "numMuted"}>{props.entry.rank > 0 ? `#${props.entry.rank}` : "—"}</Text>
      </Td>
      <Td class={COLUMNS.discount}>
        <Text variant={top() ? "numAccent" : "num"} testID={top() ? `top-discount-${props.groupId}` : undefined}>
          {formatZhe(props.entry.weighted_discount_ratio)} / {formatRatio(props.entry.weighted_discount_ratio)}
        </Text>
      </Td>
      <Td class={COLUMNS.model}>
        <View class="flex-row items-center gap-2">
          <Text variant="code" selectable>
            {props.entry.model_id}
          </Text>
          <Badge label={`T${props.entry.tier}`} />
        </View>
      </Td>
      <Td class={COLUMNS.provider}>
        <View class="flex-row items-center gap-2">
          <Text variant="body">{props.entry.provider_name || props.entry.provider_tag}</Text>
          <Badge label={props.entry.quantization} />
        </View>
        <Text variant="codeMuted">{props.entry.provider_tag}</Text>
      </Td>
      <Td class={COLUMNS.price} end>
        <Text variant="num">
          {formatUsd(props.entry.real_prompt_1m)} / {formatUsd(props.entry.real_completion_1m)}
        </Text>
      </Td>
      <Td class={COLUMNS.closing} end>
        <Text variant={props.entry.closing_in_sec === null ? "numMuted" : "num"}>{closing()}</Text>
      </Td>
      <Td class={COLUMNS.latency} end>
        <Text variant="num">{formatMs(props.entry.latency_p90_ms)}</Text>
      </Td>
      <Td class={COLUMNS.throughput} end>
        <Text variant="num">{formatTps(props.entry.throughput_p90)}</Text>
      </Td>
      <Td class={COLUMNS.status}>
        <If
          when={props.entry.cooling_down}
          else={
            <If when={props.entry.has_complete_telemetry} else={<Badge label="冷门试探" tone="neutral" />}>
              <Badge label="可用" tone="success" />
            </If>
          }
        >
          <Badge label={`冷却 ${formatDuration(remainingNow(props.entry.cooldown_remaining_sec))}`} tone="warning" />
          <Text variant="codeMuted">{props.entry.cooldown_reason}</Text>
        </If>
      </Td>
      <Td class={COLUMNS.actions}>
        <View class="flex-row items-center gap-2">
          <Button
            label="拉黑"
            icon="ban"
            size="sm"
            variant="danger"
            accessibilityLabel={`拉黑 ${props.entry.provider_tag}`}
            testID={`block-${props.groupId}-${props.entry.key}`}
            onPress={() => void blockProvider(props.groupId, props.entry.provider_tag)}
          />
          <If when={props.entry.cooling_down}>
            <Button
              label="解除冷却"
              icon="timer-off"
              size="sm"
              accessibilityLabel={`解除冷却 ${props.entry.key}`}
              testID={`clear-${props.groupId}-${props.entry.key}`}
              onPress={() => void clearCooldown(props.entry.key)}
            />
          </If>
        </View>
      </Td>
    </Tr>
  );
}

function Ladder(props: { pool: Pool }) {
  return (
    <Table label={`${props.pool.alias} 的升舱阶梯`} width="wide">
      <TableHeadRow>
        <Th class={COLUMNS.rank} label="#" />
        <Th class={COLUMNS.discount} label="含费折数" />
        <Th class={COLUMNS.model} label="模型 / 梯队" />
        <Th class={COLUMNS.provider} label="供应商 / 精度" />
        <Th class={COLUMNS.price} label="含费进货价 入 / 出 $/1M" end />
        <Th class={COLUMNS.closing} label="距关窗" end />
        <Th class={COLUMNS.latency} label="p90 首字" end />
        <Th class={COLUMNS.throughput} label="p90 吞吐" end />
        <Th class={COLUMNS.status} label="状态" />
        <Th class={COLUMNS.actions} label="操作" />
      </TableHeadRow>
      <TableBody>
        <Each of={props.pool.entries} key={(entry) => entry.key}>
          {(entry) => <EntryRow groupId={props.pool.group_id} entry={entry()} />}
        </Each>
      </TableBody>
    </Table>
  );
}

function RejectedTable(props: { pool: Pool }) {
  return (
    <Table label={`${props.pool.alias} 未入池的节点`} testID={`rejected-${props.pool.group_id}`} width="wide">
      <TableHeadRow>
        <Th class={REJECTED_COLUMNS.model} label="模型 / 梯队" />
        <Th class={REJECTED_COLUMNS.provider} label="供应商" />
        <Th class={REJECTED_COLUMNS.quantization} label="精度" />
        <Th class={REJECTED_COLUMNS.reason} label="淘汰原因" />
        <Th class={REJECTED_COLUMNS.detail} label="详情" />
      </TableHeadRow>
      <TableBody>
        <Each of={props.pool.rejected} key="index">
          {(rejected) => (
            <Tr>
              <Td class={REJECTED_COLUMNS.model}>
                <View class="flex-row items-center gap-2">
                  <Text variant="code" selectable>
                    {rejected().model_id}
                  </Text>
                  <Badge label={`T${rejected().tier}`} />
                </View>
              </Td>
              <Td class={REJECTED_COLUMNS.provider}>
                <Text variant="body">{rejected().provider_name || rejected().provider_tag || "—"}</Text>
                <Text variant="codeMuted">{rejected().provider_tag}</Text>
              </Td>
              <Td class={REJECTED_COLUMNS.quantization}>
                <Badge label={rejected().quantization || "—"} />
              </Td>
              <Td class={REJECTED_COLUMNS.reason}>
                <Text variant="code">{rejected().reason}</Text>
              </Td>
              <Td class={REJECTED_COLUMNS.detail}>
                <Text variant="muted" selectable>
                  {rejected().detail || "—"}
                </Text>
              </Td>
            </Tr>
          )}
        </Each>
      </TableBody>
    </Table>
  );
}

export function PoolCard(props: { pool: Pool; rejectedOpen: boolean; onRejectedOpenChange: (open: boolean) => void }) {
  return (
    <Card
      testID={`pool-${props.pool.group_id}`}
      header={
        <>
          <Text variant="codeTitle" heading>
            {props.pool.alias}
          </Text>
          <Badge label={props.pool.protocol} />
          <Badge label={props.pool.price_mode} />
          <Badge label={props.pool.enabled ? "已启用" : "已停用"} tone={props.pool.enabled ? "success" : "neutral"} />
          <Badge
            label={props.pool.schedule_active ? "时间窗生效" : "时间窗外"}
            tone={props.pool.schedule_active ? "neutral" : "warning"}
          />
        </>
      }
    >
      <If when={props.pool.config_error || props.pool.fetch_errors.length > 0}>
        <View class="gap-2 px-4 pt-3">
          <If when={props.pool.config_error}>
            <Banner text={`配置不合法，这个路由组没有候选：${props.pool.config_error}`} />
          </If>
          <Each of={props.pool.fetch_errors} key={(failure) => failure.model_id}>
            {(failure) => (
              <Banner tone="warning" text={`拉取 ${failure().model_id} 的端点失败，沿用上一轮的结果：${failure().error}`} />
            )}
          </Each>
        </View>
      </If>
      <If
        when={props.pool.entries.length > 0}
        else={<Empty title="没有入池的端点" hint="这个路由组的请求会直接返回 503。展开下面的未入池节点查看原因。" />}
      >
        <Ladder pool={props.pool} />
      </If>
      <If when={props.pool.rejected.length > 0}>
        <View class="border-t border-border">
          <Disclosure
            label={`未入池节点（${props.pool.rejected.length}）`}
            open={props.rejectedOpen}
            onOpenChange={props.onRejectedOpenChange}
            testID={`rejected-toggle-${props.pool.group_id}`}
          >
            <RejectedTable pool={props.pool} />
          </Disclosure>
        </View>
      </If>
    </Card>
  );
}
