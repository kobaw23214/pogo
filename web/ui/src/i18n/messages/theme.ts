export default {
  namespace: "theme",
  // Skin names are proper nouns (Paper, Lantern, Fig) and stay untranslated in
  // every locale. What is localised is the chrome around them and, under each
  // name, the two colours the skin is made of: its surface, then its accent
  // (`pair`, keyed by the skin's id in theme/themes.ts; theme.test.ts keeps the
  // two lists the same). The other six languages are in locales/*.json.
  // `appearance` is the first choice in the picker (follow the system, light,
  // dark) and `palette` the second (one of the four families); `dayNight` is
  // how a family is read out while following: its day skin and its night one.
  messages: {
    "zh-CN": {
      label: "主题外观",
      appearance: "外观",
      system: "跟随系统",
      light: "亮色",
      dark: "暗色",
      palette: "配色",
      dayNight: "白天 {day}，夜里 {night}",
      pair: {
        paper: "暖白 · 陶土",
        porcelain: "奶油白 · 钴蓝",
        lotus: "薄荷绿 · 莓红",
        wisteria: "丁香紫 · 翠绿",
        graphite: "暖黑 · 陶土",
        lantern: "深蓝 · 金",
        camellia: "松绿 · 粉",
        fig: "茄紫 · 青柠",
      },
    },
    en: {
      label: "Theme",
      appearance: "Appearance",
      system: "System",
      light: "Light",
      dark: "Dark",
      palette: "Palette",
      dayNight: "{day} by day, {night} by night",
      pair: {
        paper: "Warm white · clay",
        porcelain: "Cream · cobalt",
        lotus: "Mint · berry",
        wisteria: "Lilac · emerald",
        graphite: "Warm black · clay",
        lantern: "Navy · gold",
        camellia: "Pine · pink",
        fig: "Aubergine · lime",
      },
    },
  },
};
