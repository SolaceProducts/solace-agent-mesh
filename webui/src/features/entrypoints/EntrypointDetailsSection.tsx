// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { Workflow } from "lucide-react";

import { getSectionTitle, PageLabel, PageSection } from "@/common/layout";

import type { Gateway } from "@/types";

import { GatewayStatusIndicator } from "./GatewayStatusIndicator";
import { GatewayTypeChip } from "./GatewayTypeChip";

export const EntrypointDetailsSection = ({ gateway }: Readonly<{ gateway: Gateway }>) => (
    <>
        {getSectionTitle(Workflow, "Entrypoint Details")}
        <PageSection className="mb-8 gap-4 py-4">
            <div className="grid grid-cols-[100px_1fr] gap-4">
                <PageLabel>Name</PageLabel>
                <div className="flex items-center" data-testid="gatewayDetailName">
                    {gateway.name}
                </div>
                <PageLabel>Description</PageLabel>
                <div className="flex items-center" data-testid="gatewayDetailDescription">
                    {gateway.description}
                </div>
                <PageLabel>Type</PageLabel>
                <div className="flex items-center">
                    <GatewayTypeChip type={gateway.type} />
                </div>
                <PageLabel>Status</PageLabel>
                <div className="flex items-center gap-2">
                    <GatewayStatusIndicator gateway={gateway} />
                </div>
            </div>
        </PageSection>
    </>
);
