// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { ThemeDefinition, ThemePalette } from "./themePalette";

export const solace: ThemePalette = {
    brand: {
        wMain: "#00C895",
        wMain30: "#00C8954d",
        w30: "#B3EFDF",
        w10: "#E6FAF4",
        w60: "#66DEBF",
        w100: "#00AD93",
    },

    primary: {
        w100: "#01374E",
        w90: "#014968",
        wMain: "#015B82",
        w60: "#679DB4",
        w40: "#99BDCD",
        w20: "#CCDEE6",
        w10: "#E6EFF2",

        text: {
            wMain: "#273749",
            w100: "#000000",
            w20: "#F5F5F5",
            w10: "#FFFFFF",
        },
    },

    secondary: {
        w70: "#536574",
        w80: "#354E62",
        w8040: "#354E6266",
        w100: "#000000",
        wMain: "#8790A0",
        w40: "#CFD3D9",
        w20: "#E7E9EC",
        w10: "#F3F4F6",
        w0: "#FFFFFF",

        text: {
            wMain: "#647481",
            w50: "#B1B9C0",
        },
    },

    background: {
        w100: "#021B2F",
        wMain: "#03223B",
        w20: "#F7F8F9",
        w10: "#FFFFFF",
    },

    info: {
        w100: "#2B71B1",
        wMain: "#0591D3",
        w70: "#7CD3F6",
        w30: "#B4DEF2",
        w20: "#CDE9F6",
        w10: "#E6F4FB",
    },

    error: {
        w100: "#C33135",
        wMain: "#E94C4E",
        w70: "#ED9B9D",
        w30: "#F8C9CA",
        w20: "#FBDBDC",
        w10: "#FDEDED",
    },

    warning: {
        w100: "#E1681F",
        wMain: "#FF8E2B",
        w70: "#F8C785",
        w30: "#FFDDBF",
        w20: "#FFE8D5",
        w10: "#FFF4EA",
    },

    success: {
        w100: "#006B53",
        wMain: "#009A80",
        w70: "#6FCCBC",
        w30: "#B3E1D9",
        w20: "#CCEBE6",
        w10: "#E6F5F2",
    },

    stateLayer: {
        w10: "#03223B1a",
        w20: "#03223B33",
    },

    accent: {
        n0: {
            w100: "#2F51AD",
            wMain: "#3C69E1",
            w30: "#C5D2F6",
            w10: "#ECF0FC",
        },
        n1: {
            w100: "#1F284C",
            wMain: "#3A4880",
            w30: "#C4C8D9",
            w60: "#8991B3",
            w20: "#D8DAE6",
            w10: "#EBEDF2",
        },
        n2: {
            w100: "#165E64",
            wMain: "#009193",
            w30: "#B3DEDF",
            w20: "#CCE9E9",
            w10: "#E6F4F4",
        },
        n3: {
            w100: "#542D75",
            wMain: "#7841A8",
            w30: "#D7C6E5",
            w10: "#F2ECF6",
        },
        n4: {
            w100: "#951379",
            wMain: "#CB1AA5",
            w30: "#F2C4E8",
            w10: "#FAE8F6",
        },
        n5: {
            w100: "#D03C1B",
            wMain: "#F66651",
            w30: "#FCCEC7",
            w60: "#FAA397",
            w10: "#FEF0EE",
        },
        n6: {
            w100: "#DE7E00",
            wMain: "#FCA829",
            w40: "#FEDCA9",
            w30: "#FEE5BF",
            w10: "#FFF6EA",
        },
        n7: {
            w100: "#2DADE1",
            wMain: "#7CD3F6",
            w30: "#CBEDFB",
            w10: "#ECF9FE",
        },
        n8: {
            w100: "#4F5A63",
            wMain: "#86939E",
            w30: "#DBDFE2",
            w10: "#F3F4F5",
        },
        n9: {
            w100: "#990F0F",
            wMain: "#DA162D",
            w30: "#F4B9C0",
            w10: "#FEF1F2",
        },
    },

    learning: {
        wMain: "#033A6F",
        w90: "#022E59",
        w100: "#022343",
        w20: "#C5D8EA",
        w10: "#E9EFF6",
    },

    darkSurface: {
        bg: "#03223B",
        bgHover: "#021B2F",
        bgActive: "#021B2F",
        text: "#f5f5f5",
        textMuted: "#acbac2",
        brandMain: "#00C895",
        brandAccent: "#00ad93",
        border: "#536574",
        buttonText: "#0892ce",
        buttonTextHover: "#33b8e0",
    },

    chip: {
        bg: "#E7E9EC",
        bgHover: "#CFD3D9",
        bgPressed: "#8790A0",
        text: "#273749",
        actionText: "#015B82",
    },

    lightSurface: {
        bg: "#CFD3D9",
        bgActive: "#F3F4F6",
    },
};

export const solaceTheme: ThemeDefinition = {
    id: "light",
    label: "Solace Light",
    palette: solace,
};
