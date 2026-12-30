#ifndef LDQ_OPUS_CTL_H
#define LDQ_OPUS_CTL_H

#include "opus.h"

#ifdef __cplusplus
extern "C" {
#endif

int ldq_opus_encoder_configure_voip(OpusEncoder *enc, opus_int32 bitrate_bps, int complexity);

#ifdef __cplusplus
}
#endif

#endif /* LDQ_OPUS_CTL_H */
