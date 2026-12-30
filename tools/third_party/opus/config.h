#ifndef LDQ_OPUS_CONFIG_H
#define LDQ_OPUS_CONFIG_H

#define OPUS_BUILD 1
#define PACKAGE_VERSION "1.5.2"
#define USE_ALLOCA 1
#define HAVE_LRINTF 1
#define HAVE_LRINT 1
#define HAVE_STDINT_H 1
#define HAVE_STDLIB_H 1
#define HAVE_STRING_H 1
#define HAVE_MEMORY_H 1

#if !defined(_WIN32)
#define HAVE_ALLOCA_H 1
#endif

#if defined(_MSC_VER)
#define inline __inline
#endif

#endif /* LDQ_OPUS_CONFIG_H */
