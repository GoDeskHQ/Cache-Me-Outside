# AR* array type module. The .so is loaded with MODULE LOAD / loadmodule.

uname_S := $(shell sh -c 'uname -s 2>/dev/null || echo not')

ifeq ($(uname_S),Linux)
	SHOBJ_CFLAGS ?= -W -Wall -Wno-missing-field-initializers -fno-common -g -ggdb -std=gnu11 -O2
	SHOBJ_LDFLAGS ?= -shared
	LD ?= gcc
	CC ?= gcc
else
	SHOBJ_CFLAGS ?= -W -Wall -Wno-missing-field-initializers -dynamic -fno-common -g -ggdb -std=gnu11 -O2
	SHOBJ_LDFLAGS ?= -bundle -undefined dynamic_lookup
	LD ?= $(CC)
endif

CFLAGS_MOD = -I. -I../../src $(CFLAGS) $(SHOBJ_CFLAGS) -fPIC

.PHONY: all clean

all: array.so

array.o: array.c
	$(CC) $(CFLAGS_MOD) -c array.c -o array.o

array.so: array.o
	$(LD) -o $@ array.o $(SHOBJ_LDFLAGS) $(LIBS) -lm

clean:
	rm -f *.o array.so
