import { signal, View } from "nsh";
import type { Group } from "../api/types";
import { allGroups, deleteGroup, groupRevision, loadGroups, saveGroup, setGroupEnabled } from "../store";
import { Button } from "../ui/Button";
import { Card } from "../ui/Card";
import { confirmDestructive } from "../ui/confirm";
import { Empty } from "../ui/Empty";
import { Page } from "../ui/Page";
import { Switch } from "../ui/Switch";
import { Table, TableBody, TableHeadRow, Td, Th, Tr } from "../ui/Table";
import { Text } from "../ui/Text";
import { formatUsd, formatZhe } from "../utils/format";
import { GroupEditor } from "./GroupEditor";
import { emptyForm, formOf, type GroupForm, payloadOfForm, validateForm } from "./groupForm";

const COLUMNS = {
  alias: "min-w-48 flex-1",
  protocol: "w-28",
  mode: "w-24",
  ratio: "w-24",
  baseline: "w-40",
  models: "w-20",
  windows: "w-20",
  enabled: "w-16",
  actions: "w-44",
};

const localZoneOffset = () => -new Date().getTimezoneOffset();

async function confirmDelete(group: Group) {
  const confirmed = await confirmDestructive({
    title: `删除路由组“${group.alias}”？`,
    description: "别名立刻失效，发往它的请求返回 404。",
    confirmLabel: "删除",
  });
  if (confirmed) await deleteGroup(group.id);
}

export function Groups() {
  const editorOpen = signal(false);
  const editingId = signal<number | null>(null);
  const editingAlias = signal("");
  const form = signal<GroupForm>(emptyForm(localZoneOffset()));
  const submitted = signal(false);
  const saving = signal(false);
  const saveError = signal<string | null>(null);
  let editTicket = 0;

  const openEditor = (id: number | null, next: GroupForm) => {
    editTicket += 1;
    editingId.set(id);
    editingAlias.set(next.alias);
    form.set(next);
    submitted.set(false);
    saving.set(false);
    saveError.set(null);
    editorOpen.set(true);
  };

  const create = () => openEditor(null, emptyForm(localZoneOffset()));

  const edit = async (id: number) => {
    const ticket = ++editTicket;
    const revision = groupRevision(id);
    const latest = (await loadGroups())?.find((group) => group.id === id);
    if (ticket === editTicket && groupRevision(id) === revision && latest) {
      openEditor(id, formOf(latest, localZoneOffset()));
    }
  };

  const setEditorOpen = (open: boolean) => {
    editTicket += 1;
    saving.set(false);
    editorOpen.set(open);
  };

  const errors = () => (submitted() ? validateForm(form()) : {});

  const save = async () => {
    submitted.set(true);
    if (Object.keys(validateForm(form())).length > 0) {
      saveError.set("有字段没填对，改好标红的字段再保存。");
      return;
    }
    const ticket = editTicket;
    saving.set(true);
    saveError.set(null);
    try {
      const saved = await saveGroup(editingId(), payloadOfForm(form()));
      if (saved && ticket === editTicket) editorOpen.set(false);
    } catch (error) {
      if (ticket === editTicket) saveError.set(`保存失败：${error instanceof Error ? error.message : String(error)}`);
    } finally {
      if (ticket === editTicket) saving.set(false);
    }
  };

  return (
    <Page testID="groups-page">
      <Card
        header={
          <>
            <Text variant="section" heading>
              路由组
            </Text>
            <Text variant="caption">{allGroups().length} 个</Text>
            <View class="flex-1" />
            <Button label="新建路由组…" icon="plus" onPress={create} />
          </>
        }
      >
        <If
          when={allGroups().length > 0}
          else={<Empty title="还没有路由组" hint="新建一个路由组，把一个虚拟模型别名绑定到一组候选模型和折扣红线。" />}
        >
          <Table label="路由组">
            <TableHeadRow>
              <Th class={COLUMNS.alias} label="别名" />
              <Th class={COLUMNS.protocol} label="协议" />
              <Th class={COLUMNS.mode} label="计费" />
              <Th class={COLUMNS.ratio} label="折扣红线" end />
              <Th class={COLUMNS.baseline} label="基准价 入 / 出 $/1M" end />
              <Th class={COLUMNS.models} label="候选模型" end />
              <Th class={COLUMNS.windows} label="时间窗" end />
              <Th class={COLUMNS.enabled} label="启用" />
              <Th class={COLUMNS.actions} label="操作" />
            </TableHeadRow>
            <TableBody>
              <Each of={allGroups()} key={(group) => group.id}>
                {(group) => (
                  <Tr testID={`group-${group().id}`} dimmed={!group().enabled}>
                    <Td class={COLUMNS.alias}>
                      <Text variant="code" selectable>
                        {group().alias}
                      </Text>
                    </Td>
                    <Td class={COLUMNS.protocol}>
                      <Text variant="code">{group().protocol}</Text>
                    </Td>
                    <Td class={COLUMNS.mode}>
                      <Text variant="code">{group().price_mode}</Text>
                    </Td>
                    <Td class={COLUMNS.ratio} end>
                      <Text variant="num">{formatZhe(group().max_discount_ratio)}</Text>
                    </Td>
                    <Td class={COLUMNS.baseline} end>
                      <Text variant="num">
                        {formatUsd(group().baseline_prompt_1m)} / {formatUsd(group().baseline_completion_1m)}
                      </Text>
                    </Td>
                    <Td class={COLUMNS.models} end>
                      <Text variant="num">{group().models.length}</Text>
                    </Td>
                    <Td class={COLUMNS.windows} end>
                      <Text variant="num">{group().schedule.windows?.length ?? 0}</Text>
                    </Td>
                    <Td class={COLUMNS.enabled}>
                      <Switch
                        accessibilityLabel={`启用 ${group().alias}`}
                        checked={group().enabled}
                        onChange={(enabled) => void setGroupEnabled(group().id, enabled)}
                      />
                    </Td>
                    <Td class={COLUMNS.actions}>
                      <View class="flex-row items-center gap-2">
                        <Button
                          label="编辑…"
                          icon="pencil"
                          size="sm"
                          accessibilityLabel={`编辑 ${group().alias}`}
                          onPress={() => void edit(group().id)}
                        />
                        <Button
                          label="删除…"
                          icon="trash"
                          size="sm"
                          variant="danger"
                          accessibilityLabel={`删除 ${group().alias}`}
                          onPress={() => void confirmDelete(group())}
                        />
                      </View>
                    </Td>
                  </Tr>
                )}
              </Each>
            </TableBody>
          </Table>
        </If>
      </Card>
      <GroupEditor
        open={editorOpen()}
        onOpenChange={setEditorOpen}
        title={editingId() === null ? "新建路由组" : `编辑路由组 ${editingAlias()}`}
        form={form()}
        onChange={(next) => {
          form.set(next);
          saveError.set(null);
        }}
        errors={errors()}
        error={saveError()}
        saving={saving()}
        onSave={() => void save()}
        localZoneOffset={localZoneOffset()}
      />
    </Page>
  );
}
