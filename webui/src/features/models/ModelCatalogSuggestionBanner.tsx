// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { Info } from "lucide-react";

import { MessageBanner } from "@/common";
import { Button } from "@/ui";

import { asOfDataDate } from "./catalogSuggestionRules";
import { formatRate, rateUnitLabel } from "./modelPricing";
import type { ModelCatalogSuggestion } from "./useModelCatalogSuggestion";

export const ModelCatalogSuggestionBanner = ({ suggestion }: Readonly<{ suggestion: ModelCatalogSuggestion }>) => {
    const { entry, catalogPricing, pricingState, apply } = suggestion;
    if (!entry || pricingState === "none") return null;

    return (
        <MessageBanner
            variant="info"
            data-testid="model-catalog-suggestion"
            icon={<Info className="mt-1.5 size-5 shrink-0" />}
            message={
                <div className="flex flex-1 flex-wrap items-start justify-between gap-2">
                    <div className="flex flex-col gap-1 py-1.5">
                        {pricingState === "filled" && (
                            <span>Prices pre-filled from public list prices{asOfDataDate(entry.dataAsOf)}. Saved prices stay as entered and do not update when list prices change. Check them against your provider&apos;s rates.</span>
                        )}
                        {pricingState === "offered" && catalogPricing && (
                            <span>
                                Public list prices{asOfDataDate(entry.dataAsOf)}: {formatRate(catalogPricing.input)} input and {formatRate(catalogPricing.output)} output
                                {catalogPricing.breakOutCacheRates && `, with ${formatRate(catalogPricing.cacheRead)} cache read and ${formatRate(catalogPricing.cacheWrite)} cache write,`} {rateUnitLabel()}.
                            </span>
                        )}
                    </div>
                    {pricingState === "offered" && (
                        <Button type="button" variant="outline" size="sm" onClick={apply}>
                            Apply
                        </Button>
                    )}
                </div>
            }
        />
    );
};
