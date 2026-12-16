// A proxy can lose the upstream response even after Docker has started the operation.
// This includes Cloudflare's 52x errors (notably 524) and the node proxy's JSON 502.
export function isGatewayInterruption(status: number): boolean {
  return status === 408 || status === 502 || status === 503 || status === 504 ||
    (status >= 520 && status <= 527) || status === 530
}
