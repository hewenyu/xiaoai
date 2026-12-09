import { effect, mount, signal, View } from "nsh";
import { Head } from "nsh/web";
import { Dashboard } from "./src/pages/Dashboard";
import { Groups } from "./src/pages/Groups";
import { Login } from "./src/pages/Login";
import { Settings } from "./src/pages/Settings";
import { authState, currentApiBase, currentNotice, dismissNotice, logout, startClock } from "./src/store";
import { Banner } from "./src/ui/Banner";
import { Button } from "./src/ui/Button";
import { type TabItem, Tabs } from "./src/ui/Tabs";
import { Text } from "./src/ui/Text";

type Section = "dashboard" | "groups" | "settings";

const SECTIONS: TabItem<Section>[] = [
  { value: "dashboard", label: "实时看板" },
  { value: "groups", label: "路由组规则" },
  { value: "settings", label: "全局设置" },
];

function Console() {
  const section = signal<Section>("dashboard");
  effect(() => startClock());

  return (
    <View class="flex-1">
      <View class="min-h-12 flex-row items-center gap-4 border-b border-border bg-card px-4">
        <Text variant="brand" heading>
          or-arbiter
        </Text>
        <Tabs label="管理台页面" items={SECTIONS} value={section()} onChange={section.set} />
        <View class="flex-1" />
        <Text variant="codeMuted" testID="api-base">
          {currentApiBase()}
        </Text>
        <Button label="退出登录" variant="ghost" icon="log-out" onPress={logout} />
      </View>
      <If when={currentNotice()}>
        {(notice) => (
          <View class="px-4 pt-3">
            <Banner testID="notice" text={notice()} onDismiss={dismissNotice} />
          </View>
        )}
      </If>
      {section() === "dashboard" ? <Dashboard /> : section() === "groups" ? <Groups /> : <Settings />}
    </View>
  );
}

function App() {
  return (
    <View class="flex-1 bg-background pt-[env(safe-area-inset-top)] pb-[env(safe-area-inset-bottom)]">
      <Head title="or-arbiter 管理台" lang="zh-CN" />
      <If when={authState() === "ready"} else={<Login />}>
        <Console />
      </If>
    </View>
  );
}

mount(App);
