import { create } from "@bufbuild/protobuf";
import { type Hello, HelloSchema } from "./gen/hello/v1/hello_pb";

export const hello: Hello = create(HelloSchema, { message: "generated" });
