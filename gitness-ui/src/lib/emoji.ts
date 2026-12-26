/** The names of GitLab which the texts and the reactions use the most. */
export const emojis: Record<string, string> = {
  thumbsup: "👍", thumbsdown: "👎", smile: "😄", tada: "🎉", heart: "❤️", rocket: "🚀", eyes: "👀", thinking: "🤔", confused: "😕", joy: "😂", clap: "👏", pray: "🙏", ok_hand: "👌", raised_hands: "🙌", muscle: "💪", wave: "👋",
  fire: "🔥", sparkles: "✨", star: "⭐", "100": "💯", white_check_mark: "✅", x: "❌", warning: "⚠️", question: "❓", bug: "🐛", bulb: "💡", memo: "📝", book: "📖", lock: "🔒", key: "🔑", zap: "⚡", construction: "🚧", wrench: "🔧", package: "📦",
  hourglass: "⌛", coffee: "☕", information_source: "ℹ️", "+1": "👍", "-1": "👎",
};

/** The emoji of a reaction, or its name when it isn't a known one. */
export const emojiOf = (name: string) => emojis[name] || `:${name}:`;
