import { defineConfig } from "wxt";
import tailwindcss from "@tailwindcss/vite";

export default defineConfig({
  modules: ["@wxt-dev/module-react"],
  vite: () => ({
    plugins: [tailwindcss()],
  }),
  manifest: ({ browser }) => ({
    name: "gdl — Download Engine",
    short_name: "gdl",
    description:
      "Send browser downloads, magnets, and batch links to your local or remote gdl daemon with category routing and live queue controls.",
    permissions: [
      "downloads",
      "cookies",
      "contextMenus",
      "storage",
      "alarms",
      "notifications",
      "activeTab",
      "scripting",
      "webRequest",
    ],
    host_permissions: ["http://*/*", "https://*/*"],
    options_ui: {
      page: "options.html",
      open_in_tab: true,
    },
    icons: {
      16: "icon/16.png",
      32: "icon/32.png",
      48: "icon/48.png",
      96: "icon/96.png",
      128: "icon/128.png",
    },
    ...(browser === "firefox"
      ? {
          browser_specific_settings: {
            gecko: {
              id: "gdl-extension@divyam234.github.io",
              strict_min_version: "121.0",
              data_collection_permissions: {
                required: ["none"],
              },
            },
          },
        }
      : {}),
  }),
});
