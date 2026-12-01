import { expect, test } from "vitest";
import { greet } from "./greet";

test("greets as the repository's base says", () => {
  expect(greet("grid")).toBe("hello grid");
});
