import { signal, View } from "nsh";
import { authError, authState, currentApiBase, defaultApiBase, login } from "../store";
import { Banner } from "../ui/Banner";
import { Button } from "../ui/Button";
import { Card } from "../ui/Card";
import { Text } from "../ui/Text";
import { TextField } from "../ui/TextField";

export function Login() {
  const password = signal("");
  const apiBase = signal(currentApiBase());
  const passwordError = signal<string | null>(null);

  const submit = () => {
    if (!password()) {
      passwordError.set("输入管理密码（环境变量 ADMIN_PASSWORD 的值）。");
      return;
    }
    passwordError.set(null);
    void login(password(), apiBase().trim() || defaultApiBase());
  };

  return (
    <View class="flex-1 items-center justify-center p-6">
      <Card class="w-full max-w-sm">
        <View class="gap-4 p-5">
          <View class="gap-1">
            <Text variant="brand" heading>
              or-arbiter
            </Text>
            <Text variant="caption">管理台已锁定</Text>
          </View>
          <If when={authError()}>{(message) => <Banner testID="auth-error" text={message()} />}</If>
          <TextField
            label="管理密码"
            value={password()}
            onChange={password.set}
            masked
            error={passwordError()}
            onSubmit={submit}
          />
          <TextField
            label="管理 API 地址"
            value={apiBase()}
            onChange={apiBase.set}
            mono
            keyboardType="url"
            help="页面由 or-arbiter 托管时保持默认；本地联调填 http://127.0.0.1:8090/admin/api。"
            onSubmit={submit}
          />
          <Button label="登录" variant="primary" loading={authState() === "checking"} onPress={submit} />
        </View>
      </Card>
    </View>
  );
}
