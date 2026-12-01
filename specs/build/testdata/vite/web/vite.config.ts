import { defineConfig } from "vite";
import { greeting } from "../shared/greeting.ts";

export default defineConfig({
  define: { __GREETING__: JSON.stringify(greeting) },
  build: {
    lib: { entry: "src/greet.ts", formats: ["es"], fileName: "greet" },
  },
});
