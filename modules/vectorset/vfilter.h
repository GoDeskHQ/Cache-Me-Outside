/* VSIM FILTER expressions over an element's JSON attributes. */
#ifndef CMO_VFILTER_H
#define CMO_VFILTER_H

#include <stddef.h>

typedef struct vfExpr vfExpr;

/* Compile; NULL on a syntax error (message in err). */
vfExpr *vfCompile(const char *src, size_t len, char *err, size_t errlen);
void vfFree(vfExpr *e);
/* 1 if the attributes (JSON object text, may be NULL) satisfy the filter.
 * Missing fields, invalid JSON or type errors make the element not match. */
int vfMatch(vfExpr *e, const char *json, size_t len);
/* 1 if the text parses as a JSON object. */
int vfJsonIsObject(const char *json, size_t len);

#endif
