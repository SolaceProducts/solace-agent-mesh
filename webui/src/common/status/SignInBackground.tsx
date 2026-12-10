// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useId } from "react";

function SignInBackground() {
    const clipId = useId();

    return (
        <svg aria-hidden="true" className="absolute inset-y-0 right-0 aspect-[1116/1080] h-full w-auto" viewBox="0 0 1116 1080" fill="none" xmlns="http://www.w3.org/2000/svg">
            <g clipPath={`url(#${clipId})`}>
                <path className="fill-(--accent-n7-w10)" d="M985 398.5C1367.73 398.5 1678 81.5176 1678 -309.5C1678 -700.518 1367.73 -1017.5 985 -1017.5C602.267 -1017.5 292 -700.518 292 -309.5C292 81.5176 602.267 398.5 985 398.5Z" />
                <path className="fill-(--brand-w10)" d="M1069 1272.5C1451.73 1272.5 1762 955.518 1762 564.5C1762 173.482 1451.73 -143.5 1069 -143.5C686.267 -143.5 376 173.482 376 564.5C376 955.518 686.267 1272.5 1069 1272.5Z" />
                <path className="fill-(--accent-n7-w10)" d="M693 1922.5C1075.73 1922.5 1386 1605.52 1386 1214.5C1386 823.482 1075.73 506.5 693 506.5C310.267 506.5 0 823.482 0 1214.5C0 1605.52 310.267 1922.5 693 1922.5Z" />
            </g>
            <defs>
                <clipPath id={clipId}>
                    <rect width="1116" height="1080" />
                </clipPath>
            </defs>
        </svg>
    );
}

export { SignInBackground };
