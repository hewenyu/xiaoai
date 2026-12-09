import { signal, View } from "nsh";
import type { SettingsUpdate } from "../api/types";
import { currentSettings, saveSettings } from "../store";
import { Badge } from "../ui/Badge";
import { Banner } from "../ui/Banner";
import { Button } from "../ui/Button";
import { Card } from "../ui/Card";
import { FormSection } from "../ui/Field";
import { Page } from "../ui/Page";
import { Switch } from "../ui/Switch";
import { Text } from "../ui/Text";
import { TextField } from "../ui/TextField";

const FEE_RANGE = { min: 0.01, max: 100 };
const POLL_RANGE = { min: 5, max: 86400 };
const STICKY_RANGE = { min: 0, max: 604800 };

function numberIn(text: string, range: { min: number; max: number }, integer: boolean): number | null {
  if (text.trim() === "") return null;
  const value = Number(text);
  if (!Number.isFinite(value) || value < range.min || value > range.max) return null;
  return integer && !Number.isInteger(value) ? null : value;
}

export function Settings() {
  const loaded = currentSettings();
  const newApiKey = signal("");
  const feeMultiplier = signal(String(loaded?.fee_multiplier ?? ""));
  const pollIntervalSec = signal(String(loaded?.poll_interval_sec ?? ""));
  const stickyTtlSec = signal(String(loaded?.sticky_ttl_sec ?? ""));
  const allowNullTelemetry = signal(loaded?.allow_null_telemetry ?? false);
  const submitted = signal(false);
  const saving = signal(false);
  const failure = signal<string | null>(null);
  const saved = signal(false);

  const fee = () => numberIn(feeMultiplier(), FEE_RANGE, false);
  const poll = () => numberIn(pollIntervalSec(), POLL_RANGE, true);
  const sticky = () => numberIn(stickyTtlSec(), STICKY_RANGE, true);
  const shown = (error: string, valid: boolean) => (submitted() && !valid ? error : null);

  const edit = (field: { set: (value: string) => void }) => (value: string) => {
    saved.set(false);
    field.set(value);
  };

  const save = async () => {
    submitted.set(true);
    saved.set(false);
    const [feeValue, pollValue, stickyValue] = [fee(), poll(), sticky()];
    if (feeValue === null || pollValue === null || stickyValue === null) return;
    const update: SettingsUpdate = {
      fee_multiplier: feeValue,
      poll_interval_sec: pollValue,
      allow_null_telemetry: allowNullTelemetry(),
      sticky_ttl_sec: stickyValue,
    };
    const key = newApiKey().trim();
    if (key) update.openrouter_api_key = key;
    saving.set(true);
    failure.set(null);
    try {
      const result = await saveSettings(update);
      if (result) {
        newApiKey.set("");
        saved.set(true);
        failure.set(result.refresh_error ? `已保存，但刷新路由表出错：${result.refresh_error}` : null);
      }
    } catch (error) {
      failure.set(`保存失败：${error instanceof Error ? error.message : String(error)}`);
    } finally {
      saving.set(false);
    }
  };

  return (
    <Page testID="settings-page">
      <Card class="max-w-2xl">
        <View class="gap-6 p-4">
          <FormSection title="OpenRouter API Key" description="密钥只写入不读出；页面上只显示脱敏后的串。">
            <If
              when={currentSettings()?.has_openrouter_api_key}
              else={<Banner tone="warning" testID="api-key-missing" text="未配置 OpenRouter 密钥：代理入口没有可用模型，所有请求返回 503。" />}
            >
              <View class="flex-row items-center gap-2">
                <Badge label="已配置" tone="success" />
                <Text variant="code" testID="api-key-masked">
                  {currentSettings()?.openrouter_api_key_masked}
                </Text>
              </View>
            </If>
            <TextField
              label="新密钥"
              value={newApiKey()}
              onChange={edit(newApiKey)}
              masked
              mono
              placeholder="sk-or-v1-…"
              help="留空保存时保留原密钥；填入后保存会替换它并立即重新拉取端点。"
            />
          </FormSection>

          <FormSection title="定价与轮询">
            <TextField
              label="充值手续费乘数 fee_multiplier"
              value={feeMultiplier()}
              onChange={edit(feeMultiplier)}
              mono
              keyboardType="decimal-pad"
              help="含费成本 = OpenRouter 裸价 × 这个乘数。"
              error={shown(`填 ${FEE_RANGE.min} 到 ${FEE_RANGE.max} 之间的数。`, fee() !== null)}
            />
            <TextField
              label="轮询周期 poll_interval_sec"
              value={pollIntervalSec()}
              onChange={edit(pollIntervalSec)}
              mono
              unit="秒"
              keyboardType="number-pad"
              error={shown(`填 ${POLL_RANGE.min} 到 ${POLL_RANGE.max} 之间的整数。`, poll() !== null)}
            />
            <TextField
              label="会话保持 sticky_ttl_sec"
              value={stickyTtlSec()}
              onChange={edit(stickyTtlSec)}
              mono
              unit="秒"
              keyboardType="number-pad"
              help="同一会话在这段时间内优先回到上次命中的端点；0 关闭。"
              error={shown(`填 ${STICKY_RANGE.min} 到 ${STICKY_RANGE.max} 之间的整数。`, sticky() !== null)}
            />
            <View class="gap-1">
              <Switch
                label="允许无测速节点队尾试探 allow_null_telemetry"
                checked={allowNullTelemetry()}
                onChange={(checked) => {
                  saved.set(false);
                  allowNullTelemetry.set(checked);
                }}
              />
              <Text variant="caption">打开后，30 分钟测速不完整的冷门节点也入池，排在测速完整的节点之后。</Text>
            </View>
          </FormSection>

          <If when={failure()}>{(message) => <Banner testID="settings-error" text={message()} />}</If>
          <View class="flex-row items-center gap-3">
            <Button label="保存设置" variant="primary" loading={saving()} onPress={() => void save()} />
            <If when={saved()}>
              <Text variant="success" testID="settings-saved">
                已保存
              </Text>
            </If>
          </View>
        </View>
      </Card>
    </Page>
  );
}
