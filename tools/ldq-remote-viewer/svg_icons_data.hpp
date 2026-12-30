#pragma once

#include <cstddef>

namespace ldq_viewer {

struct SvgStrokeIconSpec {
  const char* const* strokePaths;
  size_t strokeCount;
  const char* const* fillPaths;
  size_t fillCount;
  float strokeWidth;  // On 1024x1024 coordinate grid.
};

inline constexpr const char* kSvgStrokePathsControlPanel[] = {
    "M 200.5 119.5 H 823.5 A 93.9 93.9 0 0 1 917.3 213.3 V 640 A 93.9 93.9 0 0 1 823.5 733.9 H 200.5 A 93.9 93.9 0 0 1 106.7 640 V 213.3 A 93.9 93.9 0 0 1 200.5 119.5 Z",
    "M 320 887.5 H 704",
    "M 247.5 320 H 520.5",
    "M 558.9 251.7 H 627.2 A 38.4 38.4 0 0 1 665.6 290.1 V 349.9 A 38.4 38.4 0 0 1 627.2 388.3 H 558.9 A 38.4 38.4 0 0 1 520.5 349.9 V 290.1 A 38.4 38.4 0 0 1 558.9 251.7 Z",
    "M 665.6 320 H 776.5",
    "M 247.5 533.3 H 358.4",
    "M 396.8 465.1 H 465.1 A 38.4 38.4 0 0 1 503.5 503.5 V 563.2 A 38.4 38.4 0 0 1 465.1 601.6 H 396.8 A 38.4 38.4 0 0 1 358.4 563.2 V 503.5 A 38.4 38.4 0 0 1 396.8 465.1 Z",
    "M 503.5 533.3 H 776.5",
};
inline constexpr SvgStrokeIconSpec kSvgIconControlPanel{kSvgStrokePathsControlPanel, 8, nullptr, 0, 70.83f};

inline constexpr const char* kSvgStrokePathsPower[] = {
    "M 512 128 V 477.9",
    "M 725.3 290.1 A 332.8 332.8 0 1 1 298.7 290.1",
};
inline constexpr SvgStrokeIconSpec kSvgIconPower{kSvgStrokePathsPower, 2, nullptr, 0, 74.67f};

inline constexpr const char* kSvgStrokePathsFullscreen[] = {
    "M 221.9 136.5 H 802.1 A 85.3 85.3 0 0 1 887.5 221.9 V 802.1 A 85.3 85.3 0 0 1 802.1 887.5 H 221.9 A 85.3 85.3 0 0 1 136.5 802.1 V 221.9 A 85.3 85.3 0 0 1 221.9 136.5 Z",
    "M 537.6 332.8 H 691.2 V 486.4",
    "M 486.4 691.2 H 332.8 V 537.6",
};
inline constexpr SvgStrokeIconSpec kSvgIconFullscreen{kSvgStrokePathsFullscreen, 3, nullptr, 0, 74.67f};

inline constexpr const char* kSvgStrokePathsAudioOn[] = {
    "M 128 384 H 281.6 L 503.5 204.8 V 819.2 L 281.6 640 H 128 Z",
    "M 635.7 384 A 174.9 174.9 0 0 1 635.7 640",
    "M 733.9 256 A 332.8 332.8 0 0 1 733.9 768",
};
inline constexpr SvgStrokeIconSpec kSvgIconAudioOn{kSvgStrokePathsAudioOn, 3, nullptr, 0, 72.53f};

inline constexpr const char* kSvgStrokePathsAudioOff[] = {
    "M 128 384 H 281.6 L 503.5 204.8 V 819.2 L 281.6 640 H 128 Z",
    "M 657.1 392.5 L 887.5 631.5",
    "M 887.5 392.5 L 657.1 631.5",
};
inline constexpr SvgStrokeIconSpec kSvgIconAudioOff{kSvgStrokePathsAudioOff, 3, nullptr, 0, 72.53f};

inline constexpr const char* kSvgStrokePathsMicOn[] = {
    "M 369.7 262.1 A 142.3 142.3 0 0 1 654.3 262.1 V 454.3 A 142.3 142.3 0 0 1 369.7 454.3 Z",
    "M 242.8 473.6 A 269.2 269.2 0 0 0 781.2 473.6",
    "M 512 742.8 V 896.6",
    "M 414.8 896.6 H 609.2",
};
inline constexpr SvgStrokeIconSpec kSvgIconMicOn{kSvgStrokePathsMicOn, 4, nullptr, 0, 69.97f};

inline constexpr const char* kSvgStrokePathsMicOff[] = {
    "M 369.7 262.1 A 142.3 142.3 0 0 1 654.3 262.1 V 454.3 A 142.3 142.3 0 0 1 369.7 454.3 Z",
    "M 242.8 473.6 A 269.2 269.2 0 0 0 781.2 473.6",
    "M 512 742.8 V 896.6",
    "M 414.8 896.6 H 609.2",
    "M 188 188 L 836 836",
};
inline constexpr SvgStrokeIconSpec kSvgIconMicOff{kSvgStrokePathsMicOff, 5, nullptr, 0, 69.97f};

inline constexpr const char* kSvgStrokePathsRefresh[] = {
    "M 836.3 588.8 A 332.8 332.8 0 1 1 759.5 298.7",
    "M 759.5 123.7 V 298.7 H 584.5",
};
inline constexpr SvgStrokeIconSpec kSvgIconRefresh{kSvgStrokePathsRefresh, 2, nullptr, 0, 74.67f};

inline constexpr const char* kSvgStrokePathsKeyboard[] = {
    "M 187.7 221.9 H 836.3 A 85.3 85.3 0 0 1 921.6 307.2 V 716.8 A 85.3 85.3 0 0 1 836.3 802.1 H 187.7 A 85.3 85.3 0 0 1 102.4 716.8 V 307.2 A 85.3 85.3 0 0 1 187.7 221.9 Z",
    "M 256 401.1 H 260.3",
    "M 409.6 401.1 H 413.9",
    "M 563.2 401.1 H 567.5",
    "M 716.8 401.1 H 721.1",
    "M 256 537.6 H 260.3",
    "M 409.6 537.6 H 413.9",
    "M 563.2 537.6 H 567.5",
    "M 768 401.1 V 665.6 H 691.2",
    "M 256 665.6 H 571.7",
};
inline constexpr SvgStrokeIconSpec kSvgIconKeyboard{kSvgStrokePathsKeyboard, 10, nullptr, 0, 69.12f};

inline constexpr const char* kSvgStrokePathsViewOnly[] = {
    "M 98.1 512 C 204.8 311.5 345.6 221.9 512 221.9 C 678.4 221.9 819.2 311.5 925.9 512 C 819.2 712.5 678.4 802.1 512 802.1 C 345.6 802.1 204.8 712.5 98.1 512 Z",
    "M 375.5 512 A 136.5 136.5 0 1 0 648.5 512 A 136.5 136.5 0 1 0 375.5 512 Z",
};
inline constexpr SvgStrokeIconSpec kSvgIconViewOnly{kSvgStrokePathsViewOnly, 2, nullptr, 0, 73.39f};

inline constexpr const char* kSvgStrokePathsPip[] = {
    "M 452.3 827.7 H 221.9 A 93.9 93.9 0 0 1 128 733.9 V 290.1 A 93.9 93.9 0 0 1 221.9 196.3 H 802.1 A 93.9 93.9 0 0 1 896 290.1 V 486.4",
    "M 601.6 580.3 H 840.5 A 64 64 0 0 1 904.5 644.3 V 772.3 A 64 64 0 0 1 840.5 836.3 H 601.6 A 64 64 0 0 1 537.6 772.3 V 644.3 A 64 64 0 0 1 601.6 580.3 Z",
    "M 290.1 358.4 L 477.9 537.6",
    "M 332.8 537.6 H 477.9 V 392.5",
};
inline constexpr SvgStrokeIconSpec kSvgIconPip{kSvgStrokePathsPip, 4, nullptr, 0, 71.68f};

inline constexpr const char* kSvgStrokePathsNavDisplay[] = {
    "M 196.3 145.1 H 827.7 A 85.3 85.3 0 0 1 913.1 230.4 V 631.5 A 85.3 85.3 0 0 1 827.7 716.8 H 196.3 A 85.3 85.3 0 0 1 110.9 631.5 V 230.4 A 85.3 85.3 0 0 1 196.3 145.1 Z",
    "M 110.9 554.7 H 913.1",
    "M 409.6 716.8 V 870.4",
    "M 614.4 716.8 V 870.4",
    "M 290.1 870.4 H 733.9",
};
inline constexpr const char* kSvgFillPathsNavDisplay[] = {
    "M 477.9 635.7 A 34.1 34.1 0 1 0 546.1 635.7 A 34.1 34.1 0 1 0 477.9 635.7 Z",
};
inline constexpr SvgStrokeIconSpec kSvgIconNavDisplay{kSvgStrokePathsNavDisplay, 5, kSvgFillPathsNavDisplay, 1, 71.68f};

inline constexpr const char* kSvgStrokePathsNavInput[] = {
    "M 170.7 512 H 793.6",
    "M 273.1 409.6 L 136.5 512 L 273.1 614.4",
    "M 332.8 512 C 392.5 512 426.7 315.7 529.1 315.7 H 588.8",
    "M 605.9 251.7 H 691.2 A 17.1 17.1 0 0 1 708.3 268.8 V 354.1 A 17.1 17.1 0 0 1 691.2 371.2 H 605.9 A 17.1 17.1 0 0 1 588.8 354.1 V 268.8 A 17.1 17.1 0 0 1 605.9 251.7 Z",
    "M 452.3 512 C 512 512 546.1 708.3 640 708.3 H 682.7",
    "M 682.7 708.3 A 59.7 59.7 0 1 0 802.1 708.3 A 59.7 59.7 0 1 0 682.7 708.3 Z",
    "M 797.9 512 A 64 64 0 1 0 925.9 512 A 64 64 0 1 0 797.9 512 Z",
};
inline constexpr SvgStrokeIconSpec kSvgIconNavInput{kSvgStrokePathsNavInput, 7, nullptr, 0, 69.12f};

inline constexpr const char* kSvgStrokePathsNavSecurity[] = {
    "M 512 110.9 L 853.3 230.4 V 486.4 C 853.3 686.9 712.5 844.8 512 913.1 C 311.5 844.8 170.7 686.9 170.7 486.4 V 230.4 Z",
    "M 366.9 516.3 L 469.3 618.7 L 665.6 418.1",
};
inline constexpr SvgStrokeIconSpec kSvgIconNavSecurity{kSvgStrokePathsNavSecurity, 2, nullptr, 0, 73.39f};

inline constexpr const char* kSvgStrokePathsNavNotify[] = {
    "M 512 110.9 V 187.7",
    "M 264.5 435.2 A 247.5 247.5 0 0 1 759.5 435.2 V 546.1 C 759.5 627.2 793.6 691.2 844.8 733.9 C 874.7 759.5 857.6 802.1 819.2 802.1 H 204.8 C 166.4 802.1 149.3 759.5 179.2 733.9 C 230.4 691.2 264.5 627.2 264.5 546.1 Z",
    "M 409.6 802.1 A 102.4 102.4 0 0 0 614.4 802.1",
};
inline constexpr SvgStrokeIconSpec kSvgIconNavNotify{kSvgStrokePathsNavNotify, 3, nullptr, 0, 71.68f};

inline constexpr const char* kSvgStrokePathsNavNetwork[] = {
    "M 136.5 512 A 375.5 375.5 0 1 0 887.5 512 A 375.5 375.5 0 1 0 136.5 512 Z",
    "M 136.5 512 H 887.5",
    "M 512 136.5 V 887.5",
    "M 512 136.5 C 622.9 238.9 682.7 371.2 682.7 512 C 682.7 652.8 622.9 785.1 512 887.5",
    "M 512 136.5 C 401.1 238.9 341.3 371.2 341.3 512 C 341.3 652.8 401.1 785.1 512 887.5",
    "M 196.3 332.8 C 298.7 371.2 405.3 388.3 512 388.3 C 618.7 388.3 725.3 371.2 827.7 332.8",
    "M 196.3 691.2 C 298.7 652.8 405.3 635.7 512 635.7 C 618.7 635.7 725.3 652.8 827.7 691.2",
};
inline constexpr SvgStrokeIconSpec kSvgIconNavNetwork{kSvgStrokePathsNavNetwork, 7, nullptr, 0, 66.56f};

inline constexpr const char* kSvgStrokePathsNavFiles[] = {
    "M 119.5 256 A 85.3 85.3 0 0 1 204.8 170.7 H 375.5 C 405.3 170.7 430.9 183.5 448 204.8 L 516.3 281.6 H 819.2 A 85.3 85.3 0 0 1 904.5 366.9 V 776.5 A 85.3 85.3 0 0 1 819.2 861.9 H 204.8 A 85.3 85.3 0 0 1 119.5 776.5 Z",
    "M 358.4 486.4 H 665.6 L 588.8 409.6",
    "M 665.6 674.1 H 358.4 L 435.2 750.9",
};
inline constexpr SvgStrokeIconSpec kSvgIconNavFiles{kSvgStrokePathsNavFiles, 3, nullptr, 0, 70.40f};

inline constexpr const char* kSvgStrokePathsNavP2P[] = {
    "M 631.5 221.9 A 85.3 85.3 0 1 0 802.1 221.9 A 85.3 85.3 0 1 0 631.5 221.9 Z",
    "M 563.2 490.7 A 153.6 153.6 0 0 1 870.4 490.7",
    "M 221.9 563.2 A 85.3 85.3 0 1 0 392.5 563.2 A 85.3 85.3 0 1 0 221.9 563.2 Z",
    "M 153.6 832 A 153.6 153.6 0 0 1 460.8 832",
    "M 153.6 392.5 V 281.6 A 128 128 0 0 1 281.6 153.6 H 409.6",
    "M 870.4 631.5 V 742.4 A 128 128 0 0 1 742.4 870.4 H 614.4",
};
inline constexpr SvgStrokeIconSpec kSvgIconNavP2P{kSvgStrokePathsNavP2P, 6, nullptr, 0, 69.97f};

inline constexpr const char* kSvgStrokePathsNavAudio[] = {
    "M 129.3 390.2 H 283.8 L 486.8 231.2 V 792.8 L 283.8 633.8 H 129.3 Z",
    "M 637.5 360.0 A 226.3 226.3 0 0 1 637.5 664.0",
    "M 776.9 225.7 A 414.9 414.9 0 0 1 776.9 798.3",
};
inline constexpr SvgStrokeIconSpec kSvgIconNavAudio{kSvgStrokePathsNavAudio, 3, nullptr, 0, 71.68f};

inline constexpr const char* kSvgStrokePathsNavMore[] = {
    "M 512 119.5 L 849.1 315.7 V 708.3 L 512 904.5 L 174.9 708.3 V 315.7 Z",
    "M 384 512 A 128 128 0 1 0 640 512 A 128 128 0 1 0 384 512 Z",
};
inline constexpr SvgStrokeIconSpec kSvgIconNavMore{kSvgStrokePathsNavMore, 2, nullptr, 0, 73.39f};

inline constexpr const char* kSvgStrokePathsRotateScreen[] = {
    "M 196.3 145.1 H 375.5 A 76.8 76.8 0 0 1 452.3 221.9 V 682.7 A 76.8 76.8 0 0 1 375.5 759.5 H 196.3 A 76.8 76.8 0 0 1 119.5 682.7 V 221.9 A 76.8 76.8 0 0 1 196.3 145.1 Z",
    "M 452.3 546.1 H 802.1 A 76.8 76.8 0 0 1 878.9 622.9 V 819.2 A 76.8 76.8 0 0 1 802.1 896 H 332.8 A 76.8 76.8 0 0 1 256 819.2 V 759.5",
    "M 588.8 162.1 H 716.8 A 110.9 110.9 0 0 1 827.7 273.1 V 401.1",
    "M 742.4 324.3 L 827.7 409.6 L 913.1 324.3",
};
inline constexpr SvgStrokeIconSpec kSvgIconRotateScreen{kSvgStrokePathsRotateScreen, 4, nullptr, 0, 69.97f};

inline constexpr const char* kSvgStrokePathsAndroidNavRecents[] = {
    "M 409.6 298.7 H 793.6",
    "M 409.6 512 H 793.6",
    "M 409.6 725.3 H 793.6",
};
inline constexpr const char* kSvgFillPathsAndroidNavRecents[] = {
    "M 200.5 298.7 A 46.9 46.9 0 1 0 294.4 298.7 A 46.9 46.9 0 1 0 200.5 298.7 Z",
    "M 200.5 512 A 46.9 46.9 0 1 0 294.4 512 A 46.9 46.9 0 1 0 200.5 512 Z",
    "M 200.5 725.3 A 46.9 46.9 0 1 0 294.4 725.3 A 46.9 46.9 0 1 0 200.5 725.3 Z",
};
inline constexpr SvgStrokeIconSpec kSvgIconAndroidNavRecents{kSvgStrokePathsAndroidNavRecents, 3, kSvgFillPathsAndroidNavRecents, 3, 74.67f};

inline constexpr const char* kSvgStrokePathsAndroidNavHome[] = {
    "M 332.8 204.8 H 691.2 A 128 128 0 0 1 819.2 332.8 V 691.2 A 128 128 0 0 1 691.2 819.2 H 332.8 A 128 128 0 0 1 204.8 691.2 V 332.8 A 128 128 0 0 1 332.8 204.8 Z",
};
inline constexpr SvgStrokeIconSpec kSvgIconAndroidNavHome{kSvgStrokePathsAndroidNavHome, 1, nullptr, 0, 74.67f};

inline constexpr const char* kSvgStrokePathsAndroidNavBack[] = {
    "M 648.5 204.8 L 341.3 512 L 648.5 819.2",
};
inline constexpr SvgStrokeIconSpec kSvgIconAndroidNavBack{kSvgStrokePathsAndroidNavBack, 1, nullptr, 0, 75.95f};

}  // namespace ldq_viewer
