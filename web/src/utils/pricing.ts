export interface RedLine {
  /** 折后最高允许的含费单价，USD / 1M Tokens。 */
  realPrompt: number;
  realCompletion: number;
  /** 折算手续费之后 OpenRouter 裸价的上限，USD / 1M Tokens。 */
  barePrompt: number;
  bareCompletion: number;
}

const positiveFinite = (value: number) => Number.isFinite(value) && value > 0;

/** 任一输入不是有限正数，或 `ratio` 大于 1 时得到 `null`。 */
export function redLine(
  baselinePrompt: number,
  baselineCompletion: number,
  ratio: number,
  feeMultiplier: number,
): RedLine | null {
  if (![baselinePrompt, baselineCompletion, ratio, feeMultiplier].every(positiveFinite) || ratio > 1) return null;
  const realPrompt = baselinePrompt * ratio;
  const realCompletion = baselineCompletion * ratio;
  return {
    realPrompt,
    realCompletion,
    barePrompt: realPrompt / feeMultiplier,
    bareCompletion: realCompletion / feeMultiplier,
  };
}
