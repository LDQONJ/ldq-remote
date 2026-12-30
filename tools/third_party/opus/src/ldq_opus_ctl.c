#ifdef HAVE_CONFIG_H
#include "config.h"
#endif

#include "ldq_opus_ctl.h"

int ldq_opus_encoder_configure_voip(OpusEncoder *enc, opus_int32 bitrate_bps, int complexity) {
    int err;
    if (!enc) {
        return OPUS_BAD_ARG;
    }
    err = opus_encoder_ctl(enc, OPUS_SET_BITRATE(bitrate_bps));
    if (err != OPUS_OK) {
        return err;
    }
    (void)opus_encoder_ctl(enc, OPUS_SET_VBR(1));
    (void)opus_encoder_ctl(enc, OPUS_SET_COMPLEXITY(complexity));
    (void)opus_encoder_ctl(enc, OPUS_SET_SIGNAL(OPUS_SIGNAL_VOICE));
    (void)opus_encoder_ctl(enc, OPUS_SET_INBAND_FEC(0));
    (void)opus_encoder_ctl(enc, OPUS_SET_DTX(0));
    return OPUS_OK;
}
