// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useEffect, useRef } from "react";

import { gatewaysApi } from "@/api/gateways";

import { getErrorMessage } from "@/utils/api";

import type { Gateway, GatewayConnectionTestRequest } from "@/types";

export interface ConnectionTestOutcome {
    success: boolean;
    message: string;
}

interface ConnectionGatedSubmitOptions {
    gatewayType: string;
    gatewayId: string | undefined;
    isNew?: boolean;
    onSubmit: (gateway: Gateway) => void;
    onTestingChange: (isTesting: boolean) => void;
    onResult: (result: ConnectionTestOutcome | null) => void;
    onSavingTestChange?: (isTesting: boolean) => void;
}

const CONNECTION_GATED_TYPE = "event_mesh";

export const useConnectionGatedSubmit = ({ gatewayType, gatewayId, isNew, onSubmit, onTestingChange, onResult, onSavingTestChange }: ConnectionGatedSubmitOptions) => {
    const isTesting = useRef(false);
    const isMounted = useRef(true);

    useEffect(() => {
        isMounted.current = true;
        return () => {
            isMounted.current = false;
        };
    }, []);

    return useCallback(
        async (data: Gateway) => {
            if (gatewayType !== CONNECTION_GATED_TYPE) {
                onSubmit(data);
                return;
            }
            if (isTesting.current) return;
            isTesting.current = true;
            onTestingChange(true);
            onSavingTestChange?.(true);
            onResult(null);
            let outcome: ConnectionTestOutcome;
            try {
                const request: GatewayConnectionTestRequest = { type: gatewayType, values: data.values };
                if (!isNew && gatewayId) request.gatewayId = gatewayId;
                outcome = await gatewaysApi.testConnection(request);
            } catch (error) {
                outcome = { success: false, message: getErrorMessage(error, "Connection test failed") };
            } finally {
                isTesting.current = false;
                onTestingChange(false);
                onSavingTestChange?.(false);
            }
            onResult(outcome);
            if (outcome.success && isMounted.current) onSubmit(data);
        },
        [gatewayType, gatewayId, isNew, onSubmit, onTestingChange, onResult, onSavingTestChange]
    );
};
