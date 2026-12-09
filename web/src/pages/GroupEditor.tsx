import { signal, View } from "nsh";
import type { PriceMode, Protocol } from "../api/types";
import { currentSettings } from "../store";
import { Button, IconButton } from "../ui/Button";
import { Card } from "../ui/Card";
import { Checkbox } from "../ui/Checkbox";
import { Field, FormSection } from "../ui/Field";
import { Select, type SelectOption } from "../ui/Select";
import { Sheet } from "../ui/Sheet";
import { Switch } from "../ui/Switch";
import { Tag } from "../ui/Tag";
import { Text } from "../ui/Text";
import { TextField } from "../ui/TextField";
import { type ChipOption, ToggleChips } from "../ui/ToggleChips";
import { describeUtcWindow, formatUsd, WEEKDAY_LABELS } from "../utils/format";
import { redLine } from "../utils/pricing";
import { formatOffset, unixToZoned, type Weekday, zonedToUnix } from "../utils/schedule";
import {
  type FormErrors,
  type GroupForm,
  type ModelRow,
  newModelRow,
  newWindowRow,
  QUANTIZATIONS,
  rezone,
  utcWindowsOf,
  type WindowRow,
} from "./groupForm";

const MINUTES_PER_HOUR = 60;
const WHOLE_HOUR_OFFSETS = Array.from({ length: 27 }, (_, index) => (index - 12) * MINUTES_PER_HOUR);
const FRACTIONAL_OFFSETS = [-210, 210, 270, 330, 345, 390, 570];

const PROTOCOLS: SelectOption<Protocol>[] = [
  { value: "both", title: "both（两种协议都接受）" },
  { value: "messages", title: "messages（Anthropic /v1/messages）" },
  { value: "responses", title: "responses（OpenAI /v1/responses）" },
];

const PRICE_MODES: SelectOption<PriceMode>[] = [
  { value: "blended", title: "blended（输入输出按 4:1 加权）" },
  { value: "strict", title: "strict（输入输出都不超过红线）" },
];

const RATIO_PRESETS: ChipOption[] = [
  { value: "0.3", label: "3 折" },
  { value: "0.5", label: "5 折" },
  { value: "0.7", label: "7 折" },
  { value: "0.9", label: "9 折" },
  { value: "1", label: "不打折" },
];

const WEEK_ORDER: Weekday[] = ["monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"];
const WEEKDAY_OPTIONS: ChipOption<Weekday>[] = WEEK_ORDER.map((day) => ({ value: day, label: WEEKDAY_LABELS[day] }));

function zoneOptions(localOffset: number): SelectOption[] {
  const offsets = [...new Set([...WHOLE_HOUR_OFFSETS, ...FRACTIONAL_OFFSETS, localOffset])].sort((a, b) => a - b);
  return offsets.map((offset) => {
    const notes = [offset === localOffset ? "本机时区" : "", offset === 0 ? "直接按 UTC 填" : ""].filter(Boolean);
    return { value: String(offset), title: notes.length > 0 ? `${formatOffset(offset)}（${notes.join("，")}）` : formatOffset(offset) };
  });
}

const toggled = <T,>(items: T[], item: T) => (items.includes(item) ? items.filter((each) => each !== item) : [...items, item]);

/** 新建或编辑路由组的抽屉。表单内容归调用方所有：每次修改经 `onChange` 交回整份表单。 */
export function GroupEditor(props: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  form: GroupForm;
  onChange: (form: GroupForm) => void;
  errors: FormErrors;
  error: string | null;
  saving: boolean;
  onSave: () => void;
  /** 本机时区：本地时间减 UTC 的分钟数。 */
  localZoneOffset: number;
}) {
  const providerDraft = signal("");
  const patch = (partial: Partial<GroupForm>) => props.onChange({ ...props.form, ...partial });

  const patchModel = (key: number, partial: Partial<ModelRow>) =>
    patch({ models: props.form.models.map((row) => (row.key === key ? { ...row, ...partial } : row)) });
  const patchWindow = (key: number, partial: Partial<WindowRow>) =>
    patch({ windows: props.form.windows.map((row) => (row.key === key ? { ...row, ...partial } : row)) });

  const addProvider = () => {
    const slug = providerDraft().trim().toLowerCase();
    if (slug && !props.form.blockedProviders.includes(slug)) {
      patch({ blockedProviders: [...props.form.blockedProviders, slug] });
    }
    providerDraft.set("");
  };

  const feeMultiplier = () => currentSettings()?.fee_multiplier ?? Number.NaN;
  const line = () =>
    redLine(
      Number(props.form.baselinePrompt),
      Number(props.form.baselineCompletion),
      Number(props.form.ratio),
      feeMultiplier(),
    );
  const utcWindows = () => utcWindowsOf(props.form);
  const utcMoment = (text: string) => {
    const unix = text.trim() === "" ? null : zonedToUnix(text, props.form.zoneOffset);
    return unix === null ? "按上面选的时区填写，留空不限。" : `即 ${unixToZoned(unix, 0)} UTC。`;
  };
  const topLevelWindow = () => {
    const { utc_days, utc_start, utc_end } = props.form.baseSchedule;
    return utc_days?.length || utc_start !== undefined || utc_end !== undefined ? { utc_days, utc_start, utc_end } : null;
  };

  return (
    <Sheet
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={props.title}
      error={props.error}
      closeOnBackdropPress={false}
      footer={
        <>
          <Button label="取消" onPress={() => props.onOpenChange(false)} />
          <Button label="保存路由组" variant="primary" loading={props.saving} onPress={props.onSave} />
        </>
      }
    >
      <FormSection title="基础信息">
        <TextField
          label="别名 alias"
          value={props.form.alias}
          onChange={(alias) => patch({ alias })}
          mono
          placeholder="sonnet-cheap"
          help="下游请求的 model 字段写这个别名。"
          error={props.errors.alias}
        />
        <Select
          label="绑定协议"
          options={PROTOCOLS}
          value={props.form.protocol}
          onChange={(protocol) => patch({ protocol })}
        />
        <Switch label="启用这个路由组" checked={props.form.enabled} onChange={(enabled) => patch({ enabled })} />
      </FormSection>

      <FormSection title="预算与红线" description="进货价低于红线的端点才入池；没有这样的端点时请求直接返回 503。">
        <View class="grid grid-cols-2 gap-4">
          <TextField
            label="输入基准价 baseline_prompt_1m"
            value={props.form.baselinePrompt}
            onChange={(baselinePrompt) => patch({ baselinePrompt })}
            mono
            unit="$/1M"
            keyboardType="decimal-pad"
            error={props.errors.baselinePrompt}
          />
          <TextField
            label="输出基准价 baseline_completion_1m"
            value={props.form.baselineCompletion}
            onChange={(baselineCompletion) => patch({ baselineCompletion })}
            mono
            unit="$/1M"
            keyboardType="decimal-pad"
            error={props.errors.baselineCompletion}
          />
        </View>
        <Select
          label="计费模式"
          options={PRICE_MODES}
          value={props.form.priceMode}
          onChange={(priceMode) => patch({ priceMode })}
        />
        <View class="gap-2">
          <TextField
            label="最高折扣红线 max_discount_ratio"
            value={props.form.ratio}
            onChange={(ratio) => patch({ ratio })}
            mono
            keyboardType="decimal-pad"
            help="0.01 到 1.00；0.5 表示含费成本不超过基准价的五折。"
            error={props.errors.ratio}
          />
          <ToggleChips
            options={RATIO_PRESETS}
            selected={[String(Number(props.form.ratio))]}
            onToggle={(ratio) => patch({ ratio })}
          />
        </View>
        <Card inset testID="redline">
          <View class="gap-1 p-3">
            <If when={line()} else={<Text variant="muted">填好基准价和折扣红线后，这里显示折后的价格上限。</Text>}>
              {(limit) => (
                <>
                  <Text variant="label">折后最高允许的含费单价（基准价 × 红线）</Text>
                  <Text variant="numAccent" testID="redline-real">
                    入 {formatUsd(limit().realPrompt)} / 出 {formatUsd(limit().realCompletion)} $/1M
                  </Text>
                  <Text variant="label">OpenRouter 裸价上限（再除以手续费乘数 {feeMultiplier()}）</Text>
                  <Text variant="num" testID="redline-bare">
                    入 {formatUsd(limit().barePrompt)} / 出 {formatUsd(limit().bareCompletion)} $/1M
                  </Text>
                </>
              )}
            </If>
            <Text variant="caption">
              strict 模式下输入、输出各自不超过上限；blended 模式按 4:1 加权判定，单项最多上浮到 1.4 倍。
            </Text>
          </View>
        </Card>
      </FormSection>

      <FormSection title="升舱与冷却">
        <View class="grid grid-cols-2 gap-4">
          <TextField
            label="首包超时 failover_ttft_ms"
            value={props.form.failoverTtftMs}
            onChange={(failoverTtftMs) => patch({ failoverTtftMs })}
            mono
            unit="ms"
            keyboardType="number-pad"
            help="到点没有首包就换下一个候选。"
            error={props.errors.failoverTtftMs}
          />
          <TextField
            label="冷却时长 cooldown_sec"
            value={props.form.cooldownSec}
            onChange={(cooldownSec) => patch({ cooldownSec })}
            mono
            unit="秒"
            keyboardType="number-pad"
            help="失败的端点在这段时间内不参与选路。"
            error={props.errors.cooldownSec}
          />
        </View>
      </FormSection>

      <FormSection title="候选模型" description="梯队数字越大越优先；同一成本簇内高梯队排在前面。">
        <Field label="梯队 tier 与模型 ID" error={props.errors.models}>
          <Each of={props.form.models} key={(row) => row.key}>
            {(row, index) => (
              <View class="gap-1">
                <View class="flex-row items-start gap-2">
                  <TextField
                    class="w-20"
                    label={`梯队 ${index() + 1}`}
                    labelHidden
                    value={row().tier}
                    onChange={(tier) => patchModel(row().key, { tier })}
                    mono
                    keyboardType="number-pad"
                  />
                  <TextField
                    class="flex-1"
                    label={`模型 ${index() + 1}`}
                    labelHidden
                    value={row().modelId}
                    onChange={(modelId) => patchModel(row().key, { modelId })}
                    mono
                    placeholder="deepseek/deepseek-chat"
                    error={props.errors[`model-${row().key}`]}
                  />
                  <IconButton
                    icon="trash"
                    label={`删除模型 ${index() + 1}`}
                    onPress={() => patch({ models: props.form.models.filter((each) => each.key !== row().key) })}
                  />
                </View>
              </View>
            )}
          </Each>
        </Field>
        <Button
          label="添加模型"
          icon="plus"
          variant="outline"
          class="self-start"
          onPress={() => patch({ models: [...props.form.models, newModelRow()] })}
        />
      </FormSection>

      <FormSection title="量化精度">
        <Field label="允许入池的精度 allowed_quantizations" help="一个都不勾表示不限。">
          <View class="flex-row flex-wrap gap-x-4 gap-y-2">
            <Each of={QUANTIZATIONS}>
              {(quantization) => (
                <Checkbox
                  label={quantization()}
                  mono
                  accessibilityLabel={`允许 ${quantization()}`}
                  checked={props.form.allowedQuantizations.includes(quantization())}
                  onChange={() =>
                    patch({ allowedQuantizations: toggled(props.form.allowedQuantizations, quantization()) })
                  }
                />
              )}
            </Each>
          </View>
        </Field>
        <Field label="带工具或结构化输出的请求允许的精度 tools_quantizations" help="一个都不勾表示不限。">
          <View class="flex-row flex-wrap gap-x-4 gap-y-2">
            <Each of={QUANTIZATIONS}>
              {(quantization) => (
                <Checkbox
                  label={quantization()}
                  mono
                  accessibilityLabel={`工具调用 ${quantization()}`}
                  checked={props.form.toolsQuantizations.includes(quantization())}
                  onChange={() => patch({ toolsQuantizations: toggled(props.form.toolsQuantizations, quantization()) })}
                />
              )}
            </Each>
          </View>
        </Field>
      </FormSection>

      <FormSection title="SLA 准入阈值" description="留空表示不检查这一项。">
        <View class="grid grid-cols-2 gap-4">
          <TextField
            label="最小上下文 min_context_length"
            value={props.form.minContextLength}
            onChange={(minContextLength) => patch({ minContextLength })}
            mono
            unit="Tokens"
            keyboardType="number-pad"
            error={props.errors.minContextLength}
          />
          <TextField
            label="最低可用率 min_uptime"
            value={props.form.minUptime}
            onChange={(minUptime) => patch({ minUptime })}
            mono
            unit="%"
            keyboardType="decimal-pad"
            error={props.errors.minUptime}
          />
          <TextField
            label="最高 p90 首字延迟 max_ttft_p90_ms"
            value={props.form.maxTtftP90Ms}
            onChange={(maxTtftP90Ms) => patch({ maxTtftP90Ms })}
            mono
            unit="ms"
            keyboardType="decimal-pad"
            error={props.errors.maxTtftP90Ms}
          />
          <TextField
            label="最低 p90 吞吐 min_throughput_p90_tps"
            value={props.form.minThroughputP90Tps}
            onChange={(minThroughputP90Tps) => patch({ minThroughputP90Tps })}
            mono
            unit="TPS"
            keyboardType="decimal-pad"
            error={props.errors.minThroughputP90Tps}
          />
        </View>
      </FormSection>

      <FormSection title="手动黑名单" description="命中供应商的完整 tag、tag 里第一个 / 之前的部分或名称时，端点不入池。">
        <If when={props.form.blockedProviders.length > 0}>
          <View class="flex-row flex-wrap gap-2">
            <Each of={props.form.blockedProviders}>
              {(provider) => (
                <Tag
                  label={provider()}
                  removeLabel={`移出黑名单 ${provider()}`}
                  onRemove={() =>
                    patch({ blockedProviders: props.form.blockedProviders.filter((each) => each !== provider()) })
                  }
                />
              )}
            </Each>
          </View>
        </If>
        <View class="flex-row items-end gap-2">
          <TextField
            class="flex-1"
            label="要拉黑的供应商"
            value={providerDraft()}
            onChange={providerDraft.set}
            mono
            placeholder="deepinfra"
            onSubmit={addProvider}
          />
          <Button label="加入黑名单" variant="outline" onPress={addProvider} />
        </View>
      </FormSection>

      <FormSection title="生效时间窗" description="后端按 UTC 保存。这里按所选时区填写，换算后跨 UTC 零点的窗口会拆成两段。">
        <View class="grid grid-cols-2 gap-4">
          <Select
            label="填写用的时区"
            options={zoneOptions(props.localZoneOffset)}
            value={String(props.form.zoneOffset)}
            onChange={(offset) => props.onChange(rezone(props.form, Number(offset)))}
          />
          <TextField
            label="涨价缓冲 grace_buffer_sec"
            value={props.form.graceBufferSec}
            onChange={(graceBufferSec) => patch({ graceBufferSec })}
            mono
            unit="秒"
            keyboardType="number-pad"
            help="窗口关闭或涨价前这么久就停止使用。"
            error={props.errors.graceBufferSec}
          />
          <TextField
            label="生效时刻 valid_from"
            value={props.form.validFrom}
            onChange={(validFrom) => patch({ validFrom })}
            mono
            placeholder="2026-12-08 06:00"
            help={utcMoment(props.form.validFrom)}
            error={props.errors.validFrom}
          />
          <TextField
            label="失效时刻 valid_until"
            value={props.form.validUntil}
            onChange={(validUntil) => patch({ validUntil })}
            mono
            placeholder="2026-12-31 23:59"
            help={utcMoment(props.form.validUntil)}
            error={props.errors.validUntil}
          />
        </View>
        <Text variant="caption">时区按固定偏移换算，不随夏令时变化。</Text>

        <Each of={props.form.windows} key={(row) => row.key}>
          {(row, index) => (
            <Card inset testID={`window-${index() + 1}`}>
              <View class="gap-3 p-3">
                <View class="flex-row items-center justify-between gap-2">
                  <Text variant="label">
                    时间窗 {index() + 1}（{formatOffset(props.form.zoneOffset)}）
                  </Text>
                  <IconButton
                    icon="trash"
                    size="sm"
                    label={`删除时间窗 ${index() + 1}`}
                    onPress={() => patch({ windows: props.form.windows.filter((each) => each.key !== row().key) })}
                  />
                </View>
                <ToggleChips
                  options={WEEKDAY_OPTIONS}
                  selected={row().days}
                  onToggle={(day) => patchWindow(row().key, { days: toggled(row().days, day) })}
                />
                <View class="flex-row items-start gap-2">
                  <TextField
                    class="w-32"
                    label={`时间窗 ${index() + 1} 开始`}
                    value={row().start}
                    onChange={(start) => patchWindow(row().key, { start })}
                    mono
                    placeholder="06:00"
                  />
                  <TextField
                    class="w-32"
                    label={`时间窗 ${index() + 1} 结束`}
                    value={row().end}
                    onChange={(end) => patchWindow(row().key, { end })}
                    mono
                    placeholder="10:00"
                  />
                </View>
                <Text variant="caption">结束时间不晚于开始时间时，窗口延续到次日。</Text>
                <If when={props.errors[`window-${row().key}`]}>
                  {(message) => <Text variant="danger">{message()}</Text>}
                </If>
              </View>
            </Card>
          )}
        </Each>
        <Button
          label="添加时间窗"
          icon="plus"
          variant="outline"
          class="self-start"
          onPress={() => patch({ windows: [...props.form.windows, newWindowRow()] })}
        />

        <Card inset testID="utc-preview">
          <View class="gap-1 p-3">
            <Text variant="label">保存到 schedule.windows 的 UTC 子窗口</Text>
            <If when={utcWindows()} else={<Text variant="muted">有时间窗没填对，改好之后显示换算结果。</Text>}>
              {(windows) => (
                <If
                  when={windows().length > 0}
                  else={<Text variant="muted">没有时间窗：在起止时刻之内全天生效。</Text>}
                >
                  <Each of={windows()} key="index">
                    {(window) => <Text variant="num">UTC {describeUtcWindow(window())}</Text>}
                  </Each>
                </If>
              )}
            </If>
            <If when={topLevelWindow()}>
              {(window) => (
                <Text variant="caption">
                  这个路由组还有一个顶层 UTC 窗口（{describeUtcWindow(window())}），保存时原样保留；它和上面的子窗口同时命中才生效。
                </Text>
              )}
            </If>
          </View>
        </Card>
      </FormSection>
    </Sheet>
  );
}
