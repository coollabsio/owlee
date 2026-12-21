import { ApiError } from "@/lib/api";
export const notFound = (error: unknown) =>
  error instanceof ApiError && error.status === 404;
