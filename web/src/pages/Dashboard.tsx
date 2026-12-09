import { effect, signal, View } from "nsh";
import { forceRefresh, isRefreshing, livePools, refreshDashboard, secondsUntilNextPoll } from "../store";
import { Button } from "../ui/Button";
import { Card } from "../ui/Card";
import { Empty } from "../ui/Empty";
import { Page } from "../ui/Page";
import { Stat } from "../ui/Stat";
import { formatDuration, formatLocalTime } from "../utils/format";
import { LogsPanel } from "./LogsPanel";
import { PoolCard } from "./PoolCard";

const AUTO_REFRESH_MS = 5000;

function StatusBar() {
  const pools = () => livePools()?.pools ?? [];
  const nextPoll = () => {
    const seconds = secondsUntilNextPoll();
    return seconds === null ? "未轮询" : formatDuration(seconds);
  };
  const activeGroups = () => pools().filter((pool) => pool.enabled && pool.schedule_active && !pool.config_error).length;
  const candidates = () => pools().reduce((total, pool) => total + pool.entries.length, 0);
  return (
    <Card>
      <View class="flex-row flex-wrap items-center gap-8 px-4 py-3">
        <Stat label="下次轮询" value={nextPoll()} accent testID="next-poll" />
        <Stat label="快照编译于" value={formatLocalTime(livePools()?.compiled_at ?? null)} testID="compiled-at" />
        <Stat label="活跃路由组" value={String(activeGroups())} testID="active-groups" />
        <Stat label="入池候选" value={String(candidates())} testID="candidates" />
        <Stat label="冷却中节点" value={String(livePools()?.cooldowns.length ?? 0)} testID="cooling" />
        <View class="flex-1" />
        <Button label="强制刷新" icon="refresh-cw" loading={isRefreshing()} onPress={() => void forceRefresh()} />
      </View>
    </Card>
  );
}

export function Dashboard() {
  const rejectedOpen = signal<Record<number, boolean>>({});

  effect(() => {
    void refreshDashboard();
    const timer = setInterval(() => void refreshDashboard(), AUTO_REFRESH_MS);
    return () => clearInterval(timer);
  });

  return (
    <Page testID="dashboard-page">
      <StatusBar />
      <If
        when={livePools()}
        else={
          <Card>
            <Empty title="正在载入看板…" />
          </Card>
        }
      >
        <If
          when={(livePools()?.pools.length ?? 0) > 0}
          else={
            <Card>
              <Empty title="还没有路由组" hint="到“路由组规则”新建一个，这里就会出现它的升舱阶梯。" />
            </Card>
          }
        >
          <Each of={livePools()?.pools} key={(pool) => pool.group_id}>
            {(pool) => (
              <PoolCard
                pool={pool()}
                rejectedOpen={rejectedOpen()[pool().group_id] ?? false}
                onRejectedOpenChange={(open) => rejectedOpen.update((state) => ({ ...state, [pool().group_id]: open }))}
              />
            )}
          </Each>
        </If>
      </If>
      <LogsPanel />
    </Page>
  );
}
