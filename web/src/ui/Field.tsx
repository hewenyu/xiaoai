import { type JSX, Text, View } from "nsh";

/** 给一组控件（勾选项、标签、子表单）加上标签和说明。 */
export function Field(props: { label: string; children: JSX.Element; help?: string; error?: string | null; class?: string }) {
  const message = () => props.error ?? props.help;
  return (
    <View class={`gap-2 ${props.class ?? ""}`}>
      <Text class="text-xs font-medium text-muted-foreground">{props.label}</Text>
      {props.children}
      <If when={message()}>
        <Text class={props.error ? "text-xs text-destructive" : "text-xs text-muted-foreground"}>{message()}</Text>
      </If>
    </View>
  );
}

/** 表单里的一节：节标题和它下面的字段。 */
export function FormSection(props: { title: string; children: JSX.Element; description?: string }) {
  return (
    <View class="gap-4">
      <View class="gap-1">
        <Text role="header" class="text-sm font-semibold text-foreground">
          {props.title}
        </Text>
        <If when={props.description}>
          <Text class="text-xs text-muted-foreground">{props.description}</Text>
        </If>
      </View>
      {props.children}
    </View>
  );
}
