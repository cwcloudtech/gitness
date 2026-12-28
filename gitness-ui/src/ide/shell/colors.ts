/** The colors of a terminal. */
export const paint = (code: string) => (text: string) => `\u001b[${code}m${text}\u001b[0m`;
export const red = paint("31");
export const green = paint("32");
export const yellow = paint("33");
export const blue = paint("1;34");
export const magenta = paint("35");
export const cyan = paint("36");
export const bold = paint("1");
export const dim = paint("2");
