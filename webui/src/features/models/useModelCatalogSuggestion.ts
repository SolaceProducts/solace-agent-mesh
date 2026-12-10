// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useLayoutEffect, useMemo, useState } from "react";
import { type UseFormReturn, useWatch } from "react-hook-form";

import { useModelCatalogEntry } from "@/api/models";
import type { ModelCatalogEntry, ModelType } from "@/api/models/types";

import {
    applyPricing,
    asOfDataDate,
    decidePricing,
    decideTokens,
    maxInputTokensOf,
    type PricingDecision,
    pricingFormFromCatalog,
    samePricingForm,
    shownPricingState,
    shownTokensState,
    type SuggestionState,
    type TokensDecision,
} from "./catalogSuggestionRules";
import type { PricingFormValues } from "./modelPricing";
import type { ModelFormData } from "./modelProviderUtils";

export interface ModelCatalogSuggestion {
    entry: ModelCatalogEntry | null;
    catalogPricing: PricingFormValues | null;
    pricingState: SuggestionState;
    tokensState: TokensDecision["state"];
    apply: () => void;
}

export interface ModelCatalogLookup {
    provider: string | undefined;
    modelName: string | undefined;
    modelType: ModelType;
    offersCacheRates: boolean;
    offersMaxInputTokens: boolean;
}

interface UseModelCatalogSuggestionOptions extends ModelCatalogLookup {
    keepsValuesOfFirstModel: boolean;
    form: Pick<UseFormReturn<ModelFormData>, "setValue" | "getValues" | "control">;
}

interface Decision {
    key: string;
    model: string;
    pricing: PricingDecision;
    tokens: TokensDecision;
}

interface ValuesAtLookup {
    model: string;
    pricing: PricingFormValues | undefined;
    tokens: string | undefined;
}

function pricingCopy(pricing: PricingFormValues | undefined): PricingFormValues | undefined {
    return pricing ? { ...pricing } : undefined;
}

const NO_LOOKUP: ValuesAtLookup = { model: "", pricing: undefined, tokens: undefined };

const UNDECIDED: Decision = { key: "", model: "", pricing: { state: "none", lastFilled: null, write: null }, tokens: { state: "none", lastFilled: null, write: null } };

interface CatalogLookup {
    params: { provider: string; modelName: string; modelType: ModelType } | null;
    model: string;
}

function lookupOf(provider: string | undefined, modelName: string | undefined, modelType: ModelType): CatalogLookup {
    const trimmedName = (modelName ?? "").trim();
    if (!provider || !trimmedName) return { params: null, model: "" };
    return { params: { provider, modelName: trimmedName, modelType }, model: `${provider}|${trimmedName}` };
}

interface CatalogValues {
    pricing: PricingFormValues | null;
    tokens: number | null;
}

function catalogValuesOf(entry: ModelCatalogEntry | null, offersCacheRates: boolean, offersMaxInputTokens: boolean): CatalogValues {
    return {
        pricing: entry?.pricing ? pricingFormFromCatalog(entry.pricing, offersCacheRates) : null,
        tokens: offersMaxInputTokens ? (entry?.maxInputTokens ?? null) : null,
    };
}

function firstModelOf(keepsValuesOfFirstModel: boolean, storedFirstModel: string, lookedUpModel: string): string {
    return keepsValuesOfFirstModel && storedFirstModel === "" ? lookedUpModel : storedFirstModel;
}

interface DecisionInputs {
    entryKey: string;
    entry: ModelCatalogEntry | null;
    lookedUpModel: string;
    firstModel: string;
    current: Omit<ValuesAtLookup, "model">;
    held: ValuesAtLookup;
    catalog: CatalogValues;
}

function decide(previous: Decision, { entryKey, entry, lookedUpModel, firstModel, current, held, catalog }: DecisionInputs): Decision {
    const modelChanged = entry !== null && (previous.model || firstModel) !== lookedUpModel;
    const pricingUntouchedSinceLookup = samePricingForm(current.pricing, held.pricing);
    const tokensUntouchedSinceLookup = maxInputTokensOf(current.tokens) === maxInputTokensOf(held.tokens);
    return {
        key: entryKey,
        model: entry ? lookedUpModel : previous.model,
        pricing: decidePricing(current.pricing, catalog.pricing, previous.pricing.lastFilled, modelChanged && pricingUntouchedSinceLookup),
        tokens: decideTokens(current.tokens, catalog.tokens, previous.tokens.lastFilled, modelChanged && tokensUntouchedSinceLookup),
    };
}

function heldAfterDecision(entry: ModelCatalogEntry | null, held: ValuesAtLookup, decided: Decision): ValuesAtLookup {
    if (entry) return held;
    return { ...held, pricing: decided.pricing.write ?? held.pricing, tokens: decided.tokens.write ?? held.tokens };
}

function appliedDecision(current: Decision, pricingNow: PricingFormValues | undefined, catalogPricing: PricingFormValues | null): Decision {
    return {
        key: current.key,
        model: current.model,
        pricing: catalogPricing ? applyPricing(pricingNow, catalogPricing) : { ...current.pricing, write: null },
        tokens: { ...current.tokens, write: null },
    };
}

function writeDecision(decision: Decision, setValue: UseModelCatalogSuggestionOptions["form"]["setValue"]) {
    if (decision.pricing.write !== null) setValue("pricing", decision.pricing.write, { shouldDirty: true });
    if (decision.tokens.write !== null) setValue("maxInputTokens", decision.tokens.write, { shouldDirty: true });
}

export function useModelCatalogSuggestion({ form, keepsValuesOfFirstModel, provider, modelName, modelType, offersCacheRates, offersMaxInputTokens }: UseModelCatalogSuggestionOptions): ModelCatalogSuggestion {
    const { setValue, getValues, control } = form;
    const pricingNow = useWatch({ control, name: "pricing" });
    const tokensNow = useWatch({ control, name: "maxInputTokens" });
    const lookup = lookupOf(provider, modelName, modelType);
    const lookedUpModel = lookup.model;
    const { data } = useModelCatalogEntry(lookup.params);
    const entry = data ?? null;

    const catalog = useMemo(() => catalogValuesOf(entry, offersCacheRates, offersMaxInputTokens), [entry, offersCacheRates, offersMaxInputTokens]);
    const entryKey = entry ? `${lookedUpModel}|${entry.catalogModelId}|${offersCacheRates}|${offersMaxInputTokens}` : "";

    const [storedFirstModel, setStoredFirstModel] = useState("");
    const firstModel = firstModelOf(keepsValuesOfFirstModel, storedFirstModel, lookedUpModel);
    if (firstModel !== storedFirstModel) setStoredFirstModel(firstModel);

    const [valuesAtLookup, setValuesAtLookup] = useState<ValuesAtLookup>(NO_LOOKUP);
    let heldAtLookup = valuesAtLookup;
    if (heldAtLookup.model !== lookedUpModel) heldAtLookup = { model: lookedUpModel, pricing: pricingCopy(getValues("pricing")), tokens: getValues("maxInputTokens") };

    const [decision, setDecision] = useState<Decision>(UNDECIDED);
    if (decision.key !== entryKey) {
        const current = { pricing: getValues("pricing"), tokens: getValues("maxInputTokens") };
        const decided = decide(decision, { entryKey, entry, lookedUpModel, firstModel, current, held: heldAtLookup, catalog });
        heldAtLookup = heldAfterDecision(entry, heldAtLookup, decided);
        setDecision(decided);
    }
    if (heldAtLookup !== valuesAtLookup) setValuesAtLookup(heldAtLookup);

    useLayoutEffect(() => {
        if (decision.key === entryKey) writeDecision(decision, setValue);
    }, [decision, entryKey, setValue]);

    const apply = () => setDecision(current => appliedDecision(current, getValues("pricing"), catalog.pricing));

    const shown = decision.key === entryKey ? decision : UNDECIDED;
    return { entry, catalogPricing: catalog.pricing, pricingState: shownPricingState(shown.pricing, pricingNow, catalog.pricing), tokensState: shownTokensState(shown.tokens, tokensNow), apply };
}

export function catalogFilledHelpText(dataAsOf: string | null): string {
    return `Context window pre-filled from public model data${asOfDataDate(dataAsOf)}. Adjust it to override.`;
}
