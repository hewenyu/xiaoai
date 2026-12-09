import { createMotion, type JSX, Scroll, View } from "nsh";
import { pageEnter } from "./motion";

/** 一个页面的滚动区域。内容在页面出现时淡入。 */
export function Page(props: { children: JSX.Element; testID?: string }) {
  const enter = createMotion(pageEnter);
  return (
    <Scroll testID={props.testID} class="flex-1" contentClass="p-4">
      <View style={enter.style} class="gap-4">
        {props.children}
      </View>
    </Scroll>
  );
}
