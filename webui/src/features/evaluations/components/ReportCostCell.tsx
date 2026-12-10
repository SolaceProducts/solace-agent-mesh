// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { Tooltip, TooltipContent, TooltipTrigger } from "@/ui/tooltip";
import type { EvalRunCost } from "@/types/eval";

import { coverageNote, exactEvalCost, formatEvalCost, roundedEvalCost, unpricedRun } from "./evalCost";
import { Explained } from "./Explained";

interface ReportCostCellProps {
    readonly cost: EvalRunCost | undefined;
    readonly active: boolean;
    readonly completedAt?: string;
}

export function ReportCostCell({ cost, active, completedAt }: ReportCostCellProps) {
    const unpriced = unpricedRun(cost, active, completedAt);
    if (unpriced) {
        return <Explained text={unpriced.label} reason={`${unpriced.title}. ${unpriced.detail}`} testId="reportCost" standIn />;
    }
    const coverage = coverageNote(cost);
    return (
        <span className="inline-flex items-center gap-1.5">
            <Explained text={formatEvalCost(cost?.total)} reason={active ? `${exactEvalCost(cost?.total)} so far.` : roundedEvalCost(cost?.total)} testId="reportCost" />
            {coverage && <PartialBadge coverage={coverage} />}
        </span>
    );
}

const PARTIAL_NOTE = "Not every run could be priced, usually because a model has no price set, so this total covers only the priced runs.";

function PartialBadge({ coverage }: { readonly coverage: string }) {
    return (
        <Tooltip>
            <TooltipTrigger type="button" data-testid="reportCostPartial" className="inline-flex cursor-help items-center rounded-full border-0 bg-(--warning-w10) px-2 py-0.5 text-xs font-medium text-(--warning-wMain)">
                Partial
            </TooltipTrigger>
            <TooltipContent className="max-w-xs">{`${PARTIAL_NOTE} ${coverage}.`}</TooltipContent>
        </Tooltip>
    );
}
