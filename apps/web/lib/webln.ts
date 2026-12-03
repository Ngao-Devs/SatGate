declare global {
  interface Window {
    webln?: {
      enable: () => Promise<void>;
      sendPayment: (paymentRequest: string) => Promise<unknown>;
    };
  }
}

export type WebLnPaymentResult =
  { ok: true } | { ok: false; reason: "unavailable" | "cancelled" | "failed"; message: string };

export function hasWebLnProvider(): boolean {
  return typeof window !== "undefined" && Boolean(window.webln);
}

export async function attemptWebLnPayment(paymentRequest: string): Promise<WebLnPaymentResult> {
  if (!paymentRequest) {
    return {
      ok: false,
      reason: "failed",
      message: "No payment request is available yet.",
    };
  }

  if (!hasWebLnProvider() || !window.webln) {
    return {
      ok: false,
      reason: "unavailable",
      message:
        "No WebLN wallet detected in this browser. Scan the QR code or copy the payment request below.",
    };
  }

  try {
    await window.webln.enable();
    await window.webln.sendPayment(paymentRequest);
    return { ok: true };
  } catch (error) {
    const raw = error instanceof Error ? error.message.toLowerCase() : "";
    const isCancelled = raw.includes("cancel") || raw.includes("reject") || raw.includes("denied");

    return {
      ok: false,
      reason: isCancelled ? "cancelled" : "failed",
      message: isCancelled
        ? "WebLN payment was cancelled. You can retry WebLN or pay with the QR code or copied invoice below."
        : "WebLN payment could not be completed. Use the QR code, copy the invoice, or open your wallet below.",
    };
  }
}

export async function payWithWebLn(paymentRequest: string): Promise<boolean> {
  const result = await attemptWebLnPayment(paymentRequest);
  return result.ok;
}
