import type { CustomTheme } from "@/lib/appearance";
export const colorFields: {
  key: keyof CustomTheme;
  label: string;
  description: string;
}[] = [
  {
    key: "sidebar",
    label: "Sidebar",
    description: "The navigation on the left",
  },
  {
    key: "selected",
    label: "Selected",
    description: "The current page in the sidebar",
  },
  {
    key: "accent",
    label: "Accent",
    description: "Buttons, links, and highlights",
  },
  {
    key: "background",
    label: "Background",
    description: "Pages, cards, and panels",
  },
];
