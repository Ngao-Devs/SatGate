import { AlertTriangle, CheckCircle, CircleDot, Clock, Loader2 } from "lucide-react";

type StatusBadgeProps = {
  status: "idle" | "creating" | "paid" | "verified" | "pending" | "failed" | "expired" | string;
};

export function StatusBadge({ status }: StatusBadgeProps) {
  if (status === "paid" || status === "verified") {
    return (
      <span className="inline-flex items-center gap-1 rounded-full border border-green-200 bg-green-50 px-2.5 py-1 text-xs font-semibold text-satGreen">
        <CheckCircle size={14} aria-hidden="true" />
        Paid
      </span>
    );
  }

  if (status === "failed" || status === "expired") {
    return (
      <span className="inline-flex items-center gap-1 rounded-full border border-red-200 bg-red-50 px-2.5 py-1 text-xs font-semibold text-satRed">
        <AlertTriangle size={14} aria-hidden="true" />
        {status === "expired" ? "Expired" : "Failed"}
      </span>
    );
  }

  if (status === "creating") {
    return (
      <span className="inline-flex items-center gap-1 rounded-full border border-blue-200 bg-blue-50 px-2.5 py-1 text-xs font-semibold text-satBlue">
        <Loader2 size={14} className="motion-safe:animate-spin" aria-hidden="true" />
        Creating
      </span>
    );
  }

  if (status === "idle") {
    return (
      <span className="inline-flex items-center gap-1 rounded-full border border-slate-200 bg-slate-50 px-2.5 py-1 text-xs font-semibold text-slate-700">
        <CircleDot size={14} aria-hidden="true" />
        Ready
      </span>
    );
  }

  return (
    <span className="inline-flex items-center gap-1 rounded-full border border-amber-200 bg-amber-50 px-2.5 py-1 text-xs font-semibold text-amber-800">
      <Clock size={14} aria-hidden="true" />
      Pending
    </span>
  );
}
