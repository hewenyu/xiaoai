import { mount, signal, View } from "nsh";
import { Badge } from "./src/ui/Badge";
import { Banner } from "./src/ui/Banner";
import { Button, IconButton } from "./src/ui/Button";
import { Card } from "./src/ui/Card";
import { Checkbox } from "./src/ui/Checkbox";
import { Disclosure } from "./src/ui/Disclosure";
import { Empty } from "./src/ui/Empty";
import { Field, FormSection } from "./src/ui/Field";
import { Page } from "./src/ui/Page";
import { Select } from "./src/ui/Select";
import { Sheet } from "./src/ui/Sheet";
import { Stat } from "./src/ui/Stat";
import { Switch } from "./src/ui/Switch";
import { Table, TableBody, TableHeadRow, Td, Th, Tr } from "./src/ui/Table";
import { Tabs } from "./src/ui/Tabs";
import { Tag } from "./src/ui/Tag";
import { Text } from "./src/ui/Text";
import { TextField } from "./src/ui/TextField";
import { ToggleChips } from "./src/ui/ToggleChips";

const FRUITS = [
  { value: "apple", title: "苹果" },
  { value: "pear", title: "梨" },
];

/** `src/ui/` 每个控件的每种变体和状态。`nsh run Gallery.tsx --target web` 打开它。 */
function Gallery() {
  const presses = signal(0);
  const on = signal(true);
  const checked = signal(false);
  const fruit = signal("apple");
  const tab = signal<"one" | "two">("one");
  const open = signal(false);
  const sheet = signal(false);
  const text = signal("");
  const chips = signal<string[]>(["a"]);
  const press = () => presses.update((count) => count + 1);

  return (
    <View class="flex-1 bg-background">
      <Page testID="gallery">
        <Card header={<Text variant="section" heading>Button</Text>}>
          <View class="gap-3 p-4">
            <View class="flex-row flex-wrap items-center gap-2">
              <Button label="primary" variant="primary" onPress={press} />
              <Button label="secondary" onPress={press} />
              <Button label="outline" variant="outline" onPress={press} />
              <Button label="ghost" variant="ghost" onPress={press} />
              <Button label="danger" variant="danger" icon="ban" onPress={press} />
              <Button label="disabled" disabled onPress={press} />
              <Button label="loading" variant="primary" loading onPress={press} />
            </View>
            <View class="flex-row flex-wrap items-center gap-2">
              <Button label="sm primary" variant="primary" size="sm" onPress={press} />
              <Button label="sm secondary" size="sm" icon="plus" onPress={press} />
              <Button label="sm danger" variant="danger" size="sm" onPress={press} />
              <IconButton icon="trash" label="图标按钮" onPress={press} />
              <IconButton icon="x" label="小图标按钮" size="sm" onPress={press} />
              <Text variant="num" testID="presses">
                按了 {presses()} 次
              </Text>
            </View>
          </View>
        </Card>

        <Card header={<Text variant="section" heading>Badge、Tag、Stat、Banner</Text>}>
          <View class="gap-3 p-4">
            <View class="flex-row flex-wrap items-center gap-2">
              <Badge label="neutral" />
              <Badge label="primary" tone="primary" />
              <Badge label="success" tone="success" />
              <Badge label="warning" tone="warning" />
              <Badge label="danger" tone="danger" />
              <Tag label="deepinfra" removeLabel="移除 deepinfra" onRemove={press} />
            </View>
            <View class="flex-row gap-8">
              <Stat label="普通读数" value="21:13:02" />
              <Stat label="强调读数" value="42s" accent />
            </View>
            <Banner text="error：出错的说明。" onDismiss={press} />
            <Banner tone="warning" text="warning：配置有问题。" />
            <Banner tone="info" text="info：一条普通提示。" />
          </View>
        </Card>

        <Card header={<Text variant="section" heading>表单控件</Text>}>
          <View class="gap-6 p-4">
            <FormSection title="FormSection" description="一节的说明。">
              <View class="grid grid-cols-2 gap-4">
                <TextField label="文本" value={text()} onChange={text.set} placeholder="示例值" help="帮助说明。" />
                <TextField label="等宽带单位" value="1.055" onChange={() => {}} mono unit="$/1M" />
                <TextField label="校验没过" value="abc" onChange={() => {}} error="填一个数字。" />
                <TextField label="禁用" value="不能改" onChange={() => {}} disabled />
              </View>
              <Select label="下拉选择" options={FRUITS} value={fruit()} onChange={fruit.set} />
              <View class="flex-row flex-wrap items-center gap-6">
                <Switch label="开关" checked={on()} onChange={on.set} />
                <Switch label="禁用的开关" checked={false} onChange={() => {}} disabled />
                <Checkbox label="勾选项" checked={checked()} onChange={checked.set} />
                <Checkbox label="fp8" mono checked onChange={() => {}} />
                <Checkbox label="禁用的勾选项" checked={false} onChange={() => {}} disabled />
              </View>
              <Text variant="caption" testID="form-state">
                开关={on() ? "开" : "关"} 勾选项={checked() ? "是" : "否"} 下拉={fruit()} 小块={chips().join(",")}
              </Text>
              <Field label="ToggleChips" help="Field 的帮助说明。">
                <ToggleChips
                  options={[
                    { value: "a", label: "周一" },
                    { value: "b", label: "周二" },
                  ]}
                  selected={chips()}
                  onToggle={(value) =>
                    chips.update((list) => (list.includes(value) ? list.filter((each) => each !== value) : [...list, value]))
                  }
                />
              </Field>
            </FormSection>
          </View>
        </Card>

        <Card
          header={
            <>
              <Text variant="section" heading>
                Tabs、Table、Disclosure、Sheet
              </Text>
              <Tabs
                label="示例标签页"
                items={[
                  { value: "one", label: "第一页" },
                  { value: "two", label: "第二页" },
                ]}
                value={tab()}
                onChange={tab.set}
              />
              <Text variant="caption" testID="tab">
                当前：{tab()}
              </Text>
              <View class="flex-1" />
              <Button label="打开抽屉…" onPress={() => sheet.set(true)} />
            </>
          }
        >
          <Table label="示例表">
            <TableHeadRow>
              <Th class="flex-1" label="名称" />
              <Th class="w-24" label="数值" end />
            </TableHeadRow>
            <TableBody>
              <Tr emphasis>
                <Td class="flex-1">
                  <Text variant="code">emphasis 行</Text>
                </Td>
                <Td class="w-24" end>
                  <Text variant="numAccent">2.8 折</Text>
                </Td>
              </Tr>
              <Tr>
                <Td class="flex-1">
                  <Text variant="code">普通行</Text>
                </Td>
                <Td class="w-24" end>
                  <Text variant="num">4.75 折</Text>
                </Td>
              </Tr>
              <Tr dimmed>
                <Td class="flex-1">
                  <Text variant="code">dimmed 行</Text>
                </Td>
                <Td class="w-24" end>
                  <Text variant="numMuted">—</Text>
                </Td>
              </Tr>
            </TableBody>
          </Table>
          <View class="border-t border-border">
            <Disclosure label="展开明细" open={open()} onOpenChange={open.set}>
              <Empty title="明细内容" hint="Empty 的提示。" />
            </Disclosure>
          </View>
        </Card>

        <Card inset>
          <View class="p-3">
            <Text variant="muted">Card inset：卡片里再分出的一小块。</Text>
          </View>
        </Card>
      </Page>
      <Sheet
        open={sheet()}
        onOpenChange={sheet.set}
        title="示例抽屉"
        error="提交失败的说明。"
        footer={
          <>
            <Button label="取消" onPress={() => sheet.set(false)} />
            <Button label="保存" variant="primary" onPress={() => sheet.set(false)} />
          </>
        }
      >
        <Text>抽屉内容</Text>
      </Sheet>
    </View>
  );
}

mount(Gallery);
